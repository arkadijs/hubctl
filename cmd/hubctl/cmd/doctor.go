// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package cmd

import (
	"errors"
	"os"

	"github.com/spf13/cobra"

	"github.com/arkadijs/hubctl/cmd/hubctl/doctor"
)

var (
	doctorJson  bool
	doctorState string
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check the local environment",
	Long: `Check hubctl version, required tools, extensions (location, naming, compatibility),
cloud credentials, state encryption settings, HUBCTL_* / HUB_* environment aliases and
the state file in the current directory.

Doctor works offline and never prints secret values.
Exit code is 1 only if a check FAILs (git or bash is missing); warnings do not fail.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		report := doctor.Run(doctor.Options{StatePath: doctorState})
		if doctorJson {
			if err := report.PrintJSON(os.Stdout); err != nil {
				return err
			}
		} else {
			report.Print(os.Stdout)
		}
		if report.Failed() {
			return errors.New("doctor found problems")
		}
		return nil
	},
}

func init() {
	doctorCmd.Flags().BoolVar(&doctorJson, "json", false, "Print the report as JSON")
	doctorCmd.Flags().StringVarP(&doctorState, "state", "s", "", "Local state file to inspect (default ./hub.yaml.state)")
	RootCmd.AddCommand(doctorCmd)
}
