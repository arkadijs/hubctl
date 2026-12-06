// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package cmd

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

var initializers []func()

// RootCmd represents the base command when called without any subcommands
var RootCmd = &cobra.Command{
	Use:   "hubctl",
	Short: "Hub CTL is a stack composition and lifecycle tool",
	Long: `Hub CTL is a stack composition and lifecycle tool:
- template and stack creation, stack deploy / undeploy / backup lifecycle;
- stack and component parameters, output variables, and status`,
	SilenceUsage: true,
	// errors are printed by Execute, which also maps util.ExitError to the process exit code
	SilenceErrors: true,

	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		if err := config.Update(); err != nil {
			return err
		}
		if config.Debug {
			log.Printf("Hub CTL %s %s\n", util.Version(), runtime.Version())
		}
		return nil
	},

	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		util.PrintAllWarnings()
	},
}

// Execute runs the command tree. It is the only place that terminates the process: errors bubble
// up from the commands, pending state writes are flushed (util.Done) and only then the error is
// printed and the process exits (1, or util.ExitError.Code, for example 130 on ^C).
func Execute() {
	os.Exit(execute(context.Background()))
}

func execute(ctx context.Context) int {
	err := RootCmd.ExecuteContext(ctx)
	util.Done() // idempotent; makes sure no pending state write is lost on error paths
	if err == nil {
		return 0
	}
	code := 1
	var exit *util.ExitError
	if errors.As(err, &exit) {
		code = exit.Code
		if exit.Err == nil {
			return code
		}
	}
	fmt.Fprintln(os.Stderr, "Error:", err)
	return code
}

//lint:ignore U1000 Used by cmd commands to read config parameters from config file
func onInitialize(i ...func()) {
	initializers = append(initializers, i...)
}

func init() {
	cobra.OnInitialize(initConfig)

	RootCmd.PersistentFlags().StringVar(&config.ConfigFile, "config", "", "Config file (default is $HOME/.hubctl-config.{yaml,json} or $HOME/.hub-config.{yaml,json})")

	RootCmd.PersistentFlags().StringVar(&config.AwsProfile, "aws_profile", "", "AWS ~/.aws/credentials profile, AWS_PROFILE")
	awsRegion := firstEnv(envVarNameHubctlAwsRegion, envVarNameAwsRegion, "AWS_DEFAULT_REGION")
	RootCmd.PersistentFlags().StringVar(&config.AwsRegion, "aws_region", awsRegion, "AWS region hint (for S3 state access), AWS_DEFAULT_REGION")
	RootCmd.PersistentFlags().BoolVar(&config.AwsUseIamRoleCredentials, "aws_use_iam_role_credentials", true, "Try EC2 instance credentials")
	RootCmd.PersistentFlags().BoolVar(&config.AwsPreferProfileCredentials, "aws_prefer_profile_credentials", false, "Try AWS CLI config profile credentials first, before OS env")

	RootCmd.PersistentFlags().StringVar(&config.GcpCredentialsFile, "gcp_credentials_file", "", "Path to GCP Service Account keys JSON file, GOOGLE_APPLICATION_CREDENTIALS, see https://cloud.google.com/docs/authentication/getting-started")
	RootCmd.PersistentFlags().StringVar(&config.AzureCredentialsFile, "azure_credentials_file", "", "Path to Azure Service Principal auth JSON file, AZURE_AUTH_LOCATION, see https://docs.microsoft.com/en-us/go/azure/azure-sdk-go-authorization")

	RootCmd.PersistentFlags().BoolVarP(&config.Verbose, "verbose", "v", true, "Verbose mode")
	RootCmd.PersistentFlags().BoolVarP(&config.Debug, "debug", "d", false, "Print debug info. Or set HUBCTL_DEBUG=1 (or HUB_DEBUG=1)")
	RootCmd.PersistentFlags().BoolVar(&config.Trace, "trace", false, "Print detailed trace info. Or set HUBCTL_TRACE=1 (or HUB_TRACE=1)")
	RootCmd.PersistentFlags().StringVar(&config.LogDestination, "log-destination", "stderr", "stderr or stdout")
	RootCmd.PersistentFlags().StringVar(&config.TtyMode, "tty", "autodetect", "Terminal mode for colors, etc. true / false. Or set HUBCTL_TTY (or HUB_TTY)")

	RootCmd.PersistentFlags().BoolVar(&config.AggWarnings, "all-warnings", true, "Repeat all warnings before [successful] exit")
	RootCmd.PersistentFlags().BoolVarP(&config.Force, "force", "f", false, "Force operation despite of errors. Or set HUBCTL_FORCE=1 (or HUB_FORCE=1)")

	RootCmd.PersistentFlags().BoolVar(&config.Compressed, "compressed", true, "Write gzip compressed files")
	RootCmd.PersistentFlags().StringVar(&config.EncryptionMode, "encrypted", "if-key-set",
		"Write encrypted files if HUB_CRYPTO_PASSWORD, HUB_CRYPTO_AWS_KMS_KEY_ARN, HUB_CRYPTO_AZURE_KEYVAULT_KEY_ID, HUB_CRYPTO_GCP_KMS_KEY_NAME is set. true / false")
}

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return v
		}
	}
	return ""
}

// initConfig reads in config file and ENV variables if set.
func initConfig() {
	home, err := os.UserHomeDir()
	if err != nil {
		util.Warn("Unable to determine HOME directory: %v", err)
	}
	if config.ConfigFile != "" {
		viper.SetConfigFile(config.ConfigFile)
	} else if err == nil {
		viper.AddConfigPath(home)
		configName := ".hubctl-config"
		if !hasConfigFile(home, configName) && hasConfigFile(home, ".hub-config") {
			configName = ".hub-config"
		}
		viper.SetConfigName(configName)
	}
	viper.SetEnvPrefix("hub")
	viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_", ".", "_"))
	viper.AutomaticEnv()

	if err = viper.ReadInConfig(); err == nil {
		if config.Verbose {
			log.Printf("Using config file %s", viper.ConfigFileUsed())
		}
	}
	if viper.GetBool("force") || isTruthyEnv("HUBCTL_FORCE") {
		config.Force = true
	}
	if viper.GetBool("debug") || isTruthyEnv("HUBCTL_DEBUG") {
		config.Debug = true
	}
	if viper.GetBool("trace") || isTruthyEnv("HUBCTL_TRACE") {
		config.Trace = true
	}
	if tty := firstNonEmpty(os.Getenv("HUBCTL_TTY"), viper.GetString("tty")); tty != "" {
		config.TtyMode = tty
	}
	if pass := firstNonEmpty(os.Getenv("HUBCTL_CRYPTO_PASSWORD"), viper.GetString("crypto-password")); pass != "" {
		config.CryptoPassword = pass
	}
	if key := firstNonEmpty(os.Getenv("HUBCTL_CRYPTO_AWS_KMS_KEY_ARN"), viper.GetString("crypto-aws-kms-key-arn")); key != "" {
		config.CryptoAwsKmsKeyArn = key
	}
	if key := firstNonEmpty(os.Getenv("HUBCTL_CRYPTO_AZURE_KEYVAULT_KEY_ID"), viper.GetString("crypto-azure-keyvault-key-id")); key != "" {
		config.CryptoAzureKeyVaultKeyId = key
	}
	if key := firstNonEmpty(os.Getenv("HUBCTL_CRYPTO_GCP_KMS_KEY_NAME"), viper.GetString("crypto-gcp-kms-key-name")); key != "" {
		config.CryptoGcpKmsKeyName = key
	}

	for _, initializer := range initializers {
		initializer()
	}
}

func hasConfigFile(dir, base string) bool {
	for _, ext := range []string{".yaml", ".yml", ".json"} {
		if _, err := os.Stat(filepath.Join(dir, base+ext)); err == nil {
			return true
		}
	}
	return false
}

func isTruthyEnv(name string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	return v == "1" || v == "true" || v == "yes"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
