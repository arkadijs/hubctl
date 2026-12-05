// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

const storageKeyHelp = "Please set AZURE_STORAGE_KEY environment variable, or AZURE_SUBSCRIPTION_ID, AZURE_TENANT_ID, AZURE_CLIENT_ID, AZURE_CLIENT_SECRET"

type authFileSettings struct {
	ClientID                   string `json:"clientId"`
	ClientSecret               string `json:"clientSecret"`
	SubscriptionID             string `json:"subscriptionId"`
	TenantID                   string `json:"tenantId"`
	ActiveDirectoryEndpointURL string `json:"activeDirectoryEndpointUrl"`
	ResourceManagerEndpointURL string `json:"resourceManagerEndpointUrl"`
	StorageEndpointSuffix      string `json:"storageEndpointSuffix"`
}

func loadAuthFile() (*authFileSettings, error) {
	path := config.AzureCredentialsFile
	if path == "" {
		path = os.Getenv("AZURE_AUTH_LOCATION")
	}
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s authFileSettings
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	if config.Trace {
		log.Printf("Loaded Azure auth file from %s", path)
	}
	return &s, nil
}

func cloudConfiguration() cloud.Configuration {
	switch strings.ToLower(os.Getenv("AZURE_ENVIRONMENT")) {
	case "azureusgovernmentcloud", "usgovernment":
		return cloud.AzureGovernment
	case "azurechinacloud", "china":
		return cloud.AzureChina
	default:
		return cloud.AzurePublic
	}
}

func storageEndpointSuffix() string {
	if authFile, err := loadAuthFile(); err == nil && authFile != nil && authFile.StorageEndpointSuffix != "" {
		return authFile.StorageEndpointSuffix
	}
	switch strings.ToLower(os.Getenv("AZURE_ENVIRONMENT")) {
	case "azureusgovernmentcloud", "usgovernment":
		return "core.usgovcloudapi.net"
	case "azurechinacloud", "china":
		return "core.chinacloudapi.cn"
	case "azuregermancloud", "german":
		return "core.cloudapi.de"
	default:
		return "core.windows.net"
	}
}

func tokenCredential() (azcore.TokenCredential, error) {
	cloudCfg := cloudConfiguration()
	if authFile, err := loadAuthFile(); err != nil {
		return nil, fmt.Errorf("Unable to read Azure auth file: %v", err)
	} else if authFile != nil && authFile.TenantID != "" && authFile.ClientID != "" && authFile.ClientSecret != "" {
		opts := &azidentity.ClientSecretCredentialOptions{
			ClientOptions: azcore.ClientOptions{Cloud: cloudCfg},
		}
		cred, err := azidentity.NewClientSecretCredential(authFile.TenantID, authFile.ClientID, authFile.ClientSecret, opts)
		if err != nil {
			return nil, fmt.Errorf("Unable to create Azure credential from auth file: %v", err)
		}
		return cred, nil
	}

	opts := &azidentity.DefaultAzureCredentialOptions{
		ClientOptions: azcore.ClientOptions{Cloud: cloudCfg},
	}
	cred, err := azidentity.NewDefaultAzureCredential(opts)
	if err != nil {
		return nil, fmt.Errorf("Unable to create Azure credential: %v", err)
	}
	return cred, nil
}

func subscriptionID() (string, error) {
	if id := os.Getenv("AZURE_SUBSCRIPTION_ID"); id != "" {
		return id, nil
	}
	if authFile, err := loadAuthFile(); err == nil && authFile != nil && authFile.SubscriptionID != "" {
		return authFile.SubscriptionID, nil
	}
	return "", fmt.Errorf("AZURE_SUBSCRIPTION_ID is not set;\n\t%s", storageKeyHelp)
}

func storageManagementClient() (*armstorage.AccountsClient, error) {
	cred, err := tokenCredential()
	if err != nil {
		return nil, err
	}
	subID, err := subscriptionID()
	if err != nil {
		return nil, err
	}
	opts := &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{Cloud: cloudConfiguration()},
	}
	client, err := armstorage.NewAccountsClient(subID, cred, opts)
	if err != nil {
		return nil, fmt.Errorf("Unable to create Azure storage management client: %v", err)
	}
	return client, nil
}

func resourceGroup() (string, error) {
	osEnvVar := "AZURE_RESOURCE_GROUP_NAME"
	name := os.Getenv(osEnvVar)
	if name != "" {
		return name, nil
	}
	hardcoded := "hubctl"
	if config.Verbose {
		util.WarnOnce("Using hardcoded `%s` Azure resource group; set %s to override",
			hardcoded, osEnvVar)
	}
	return hardcoded, nil
}

func storageKeyFromApi(account string) (string, error) {
	mgmt, err := storageManagementClient()
	if err != nil {
		return "", err
	}
	resourceGroupName, err := resourceGroup()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), storageTimeout)
	defer cancel()
	resp, err := mgmt.ListKeys(ctx, resourceGroupName, account, nil)
	if err != nil {
		return "", fmt.Errorf("Error listing storage account `%s` access keys: %v;\n\t%s",
			account, err, storageKeyHelp)
	}
	for _, keyEntry := range resp.Keys {
		if keyEntry != nil && keyEntry.Value != nil && *keyEntry.Value != "" {
			return *keyEntry.Value, nil
		}
	}
	return "", fmt.Errorf("No storage account `%s` access keys found;\n\t%s", account, storageKeyHelp)
}

func storageKey(account string) (string, error) {
	vars := []string{"AZURE_STORAGE_ACCESS_KEY", "AZURE_STORAGE_KEY", "ARM_ACCESS_KEY"}
	for _, v := range vars {
		key := os.Getenv(v)
		if key != "" {
			return key, nil
		}
	}
	return storageKeyFromApi(account)
}
