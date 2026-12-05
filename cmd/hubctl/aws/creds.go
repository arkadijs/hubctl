// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package aws

import (
	"context"
	"fmt"
	"log"
	"os"

	awsaws "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	awscredentials "github.com/aws/aws-sdk-go-v2/credentials"
	awsimds "github.com/aws/aws-sdk-go-v2/feature/ec2/imds"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
)

var configCache = make(map[string]awsaws.Config)

const optionsHelp = "Try --aws_profile and --aws_region command-line options"

func cachedConfig(region, purpose string) (awsaws.Config, error) {
	key := purpose + "|" + region
	if cfg, exist := configCache[key]; exist {
		return cfg, nil
	}
	cfg, err := LoadConfig(region, purpose)
	if err != nil {
		return awsaws.Config{}, err
	}
	configCache[key] = cfg
	return cfg, nil
}

func defaultProfile() string {
	profile := "default"
	if envProfile := os.Getenv("AWS_PROFILE"); envProfile != "" {
		profile = envProfile
	}
	if config.AwsProfile != "" {
		profile = config.AwsProfile
	}
	return profile
}

func LoadConfig(region, purpose string) (awsaws.Config, error) {
	opts := make([]func(*awsconfig.LoadOptions) error, 0, 4)
	if region != "" {
		opts = append(opts, awsconfig.WithRegion(region))
	}

	if config.AwsProfile != "" || !config.AwsUseIamRoleCredentials || config.AwsPreferProfileCredentials {
		profile := defaultProfile()
		if config.Debug {
			printEC2Metadata := ""
			if config.AwsUseIamRoleCredentials {
				printEC2Metadata = " and EC2 metadata"
			}
			purposeMsg := purpose
			if purposeMsg != "" {
				purposeMsg = fmt.Sprintf(" to access %s", purposeMsg)
			}
			log.Printf("Asking `%s` AWS profile%s for credentials%s",
				profile, printEC2Metadata, purposeMsg)
		}
		if profile != "" {
			opts = append(opts, awsconfig.WithSharedConfigProfile(profile))
		}
	}

	if !config.AwsUseIamRoleCredentials {
		opts = append(opts, awsconfig.WithEC2IMDSClientEnableState(awsimds.ClientDisabled))
	}

	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		if purpose != "" {
			purpose = fmt.Sprintf(" for %s", purpose)
		}
		return awsaws.Config{}, fmt.Errorf("Error initializing AWS config%s: %v", purpose, err)
	}
	return cfg, nil
}

func ProfileCredentials(profile, purpose string) (awsaws.Credentials, error) {
	opts := make([]func(*awsconfig.LoadOptions) error, 0, 2)
	if profile != "" {
		opts = append(opts, awsconfig.WithSharedConfigProfile(profile))
	}
	if !config.AwsUseIamRoleCredentials {
		opts = append(opts, awsconfig.WithEC2IMDSClientEnableState(awsimds.ClientDisabled))
	}
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		return awsaws.Credentials{}, err
	}
	return cfg.Credentials.Retrieve(context.Background())
}

func ConfigWithStaticCredentials(region, purpose, accessKey, secretKey, token string) (awsaws.Config, error) {
	opts := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithCredentialsProvider(awscredentials.NewStaticCredentialsProvider(accessKey, secretKey, token)),
	}
	if region != "" {
		opts = append(opts, awsconfig.WithRegion(region))
	}
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(), opts...)
	if err != nil {
		if purpose != "" {
			purpose = fmt.Sprintf(" for %s", purpose)
		}
		return awsaws.Config{}, fmt.Errorf("Error initializing AWS config%s: %v", purpose, err)
	}
	return cfg, nil
}
