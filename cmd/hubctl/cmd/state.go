// Copyright (c) 2022 EPAM Systems, Inc.
//
// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"

	"github.com/spf13/cobra"

	"github.com/arkadijs/hubctl/cmd/hubctl/config"
	"github.com/arkadijs/hubctl/cmd/hubctl/state"
	"github.com/arkadijs/hubctl/cmd/hubctl/storage"
	"github.com/arkadijs/hubctl/cmd/hubctl/util"
)

var (
	stateDryRun            bool
	stateBackup            bool
	stateOutput            string
	stateElaborate         string
	stateComponent         string
	stateAllComponents     bool
	stateIncludeComponents bool
	stateObsoleteOnly      bool
	stateKeepUnmatched     bool
	stateKeepUndeclared    bool
	stateKeepOrphans       bool
	stateFormatJSON        bool
	stateFormatYAML        bool
	stateEditor            string
	stateParamEnv          string
)

var stateCmd = &cobra.Command{
	Use:   "state",
	Short: "Inspect, migrate (v1 -> v2), and edit stack state files",
	Long: `Manage compressed and encrypted Hub CTL state files (local or S3/GCS/Azure):
- migrate v1 state files to component-scoped v2 format with fuzzy output pruning;
- interactively edit decrypted state YAML in $EDITOR;
- inspect, set, drop, or prune obsolete stack and component parameters/outputs.`,
}

var stateValidateCmd = &cobra.Command{
	Use:     "validate [hub.yaml.elaborate] hub.yaml.state",
	Aliases: []string{"check"},
	Short:   "Check state file consistency (and consistency with the manifest)",
	Long: `Read a v1 or v2 state file as-is and report problems:
- state version, top-level outputs in v2, unknown statuses;
- components in state but not in manifest, and the other way around;
- duplicated or unknown 'lifecycle.order' entries;
- outputs stored under the wrong component, outputs kept by undeployed components;
- stack outputs that differ from a recomputation (needs the manifest);
- 'provides' pointing to missing components;
- stack status inconsistent with component statuses, interrupted operations.

Exit code is 1 when errors are found, 0 when only warnings or notes. Use --json for machine output.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 && len(args) != 2 {
			return errors.New("state validate expects [hub.yaml.elaborate] <hub.yaml.state>")
		}
		var elaborateFiles []string
		stateArgIdx := 0
		if len(args) == 2 {
			elaborateFiles = util.SplitPaths(args[0])
			stateArgIdx = 1
		} else if stateElaborate != "" {
			elaborateFiles = util.SplitPaths(stateElaborate)
		}
		report, err := state.ValidateStateFiles(elaborateFiles, util.SplitPaths(args[stateArgIdx]))
		if err != nil {
			return err
		}
		if stateFormatJSON {
			out, err := json.MarshalIndent(report, "", "  ")
			if err != nil {
				return err
			}
			fmt.Println(string(out))
		} else {
			fmt.Printf("State version %d, status `%s`\n", report.Version, report.Status)
			if !report.ManifestChecked {
				fmt.Println("(no manifest given: manifest and stack output checks skipped)")
			}
			for _, i := range report.Issues {
				comp := ""
				if i.Component != "" {
					comp = " [" + i.Component + "]"
				}
				fmt.Printf("%-7s %s%s: %s\n", i.Level, i.Code, comp, i.Message)
			}
			fmt.Printf("%d error(s), %d warning(s), %d note(s)\n",
				report.Count(state.LevelError), report.Count(state.LevelWarning), report.Count(state.LevelInfo))
		}
		if report.HasErrors() {
			return fmt.Errorf("state validation failed: %d error(s)", report.Count(state.LevelError))
		}
		return nil
	},
}

var stateMigrateCmd = &cobra.Command{
	Use:     "migrate [hub.yaml.elaborate] hub.yaml.state",
	Aliases: []string{"convert", "upgrade"},
	Short:   "Convert state file from v1 to v2 format with output pruning",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 && len(args) != 2 {
			return errors.New("state migrate expects [hub.yaml.elaborate] <hub.yaml.state>")
		}
		var elaborateFiles []string
		stateArgIdx := 0
		if len(args) == 2 {
			elaborateFiles = util.SplitPaths(args[0])
			stateArgIdx = 1
		} else if stateElaborate != "" {
			elaborateFiles = util.SplitPaths(stateElaborate)
		}
		stateFiles := util.SplitPaths(args[stateArgIdx])
		outputFilesList := util.SplitPaths(stateOutput)

		opts := state.MigrateOptions{
			KeepUnmatched:        stateKeepUnmatched,
			KeepUndeclared:       stateKeepUndeclared,
			KeepOrphanComponents: stateKeepOrphans,
		}
		report, err := state.MigrateStateFiles(elaborateFiles, stateFiles, outputFilesList, opts, stateDryRun, stateBackup)
		if err != nil {
			return err
		}

		prefix := ""
		if stateDryRun {
			prefix = "[dry-run] "
		}
		fmt.Printf("%sMigrated state v%d -> v%d\n", prefix, report.FromVersion, report.ToVersion)
		compNames := make([]string, 0, len(report.KeptOutputs))
		for c := range report.KeptOutputs {
			compNames = append(compNames, c)
		}
		sort.Strings(compNames)
		for _, c := range compNames {
			fmt.Printf("  component %-24s %d output(s) kept\n", c, report.KeptOutputs[c])
		}
		if len(report.FuzzyAttributions) > 0 {
			fmt.Printf("Fuzzy-attributed %d unattributed output(s):\n", len(report.FuzzyAttributions))
			for _, fa := range report.FuzzyAttributions {
				fmt.Printf("  %s -> %s (%s)\n", fa.Name, fa.Component, fa.Reason)
			}
		}
		if len(report.PrunedComponents) > 0 {
			fmt.Printf("Pruned %d orphan component(s): %v\n", len(report.PrunedComponents), report.PrunedComponents)
		}
		if len(report.PrunedOutputs) > 0 {
			fmt.Printf("Pruned %d stale/orphan output(s):\n", len(report.PrunedOutputs))
			for _, p := range report.PrunedOutputs {
				owner := p.Component
				if owner == "" {
					owner = "(unattributed)"
				}
				fmt.Printf("  %s:%s (observed in %s, reason: %s)\n", owner, p.Name, p.ObservedIn, p.Reason)
			}
		}
		return nil
	},
}

var stateEditCmd = &cobra.Command{
	Use:   "edit hub.yaml.state",
	Short: "Decrypt, edit state YAML in $EDITOR, validate, and re-save",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 {
			return errors.New("state edit expects one argument: <hub.yaml.state>")
		}
		changed, err := state.EditStateFile(util.SplitPaths(args[0]), stateEditor)
		if err != nil {
			return err
		}
		if !changed {
			fmt.Println("No changes made to state.")
		} else {
			fmt.Println("State updated.")
		}
		return nil
	},
}

var stateParamCmd = &cobra.Command{
	Use:     "param",
	Aliases: []string{"params", "parameter", "parameters"},
	Short:   "Inspect, set, drop, or prune stack parameters in state",
}

var stateParamLsCmd = &cobra.Command{
	Use:     "ls hub.yaml.state",
	Aliases: []string{"list"},
	Short:   "List stack parameters stored in state",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 {
			return errors.New("state param ls expects one argument: <hub.yaml.state>")
		}
		if stateObsoleteOnly && stateElaborate == "" {
			return errors.New("--obsolete requires -m / --elaborate <hub.yaml.elaborate>")
		}
		entries, err := state.ListStateParameters(
			util.SplitPaths(args[0]),
			util.SplitPaths(stateElaborate),
			stateComponent,
			stateObsoleteOnly,
		)
		if err != nil {
			return err
		}
		if stateFormatJSON || stateFormatYAML {
			b, err := state.FormatEntriesJSONOrYAML(entries, stateFormatJSON)
			if err != nil {
				return err
			}
			_, _ = os.Stdout.Write(b)
			if stateFormatJSON {
				fmt.Println()
			}
			return nil
		}
		for _, e := range entries {
			tag := ""
			if e.Obsolete {
				tag = " [obsolete]"
			}
			envTag := ""
			if e.Env != "" {
				envTag = fmt.Sprintf(" (env:%s)", e.Env)
			}
			fmt.Printf("%s = %s%s%s\n", e.QName, e.Value, envTag, tag)
		}
		return nil
	},
}

var stateParamGetCmd = &cobra.Command{
	Use:   "get <name> hub.yaml.state",
	Short: "Print value of a parameter stored in state",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) != 2 {
			return errors.New("state param get expects <name> <hub.yaml.state>")
		}
		val, ok, err := state.GetStateParameter(util.SplitPaths(args[1]), args[0], stateComponent)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("parameter `%s` not found in state", args[0])
		}
		fmt.Println(val)
		return nil
	},
}

var stateParamSetCmd = &cobra.Command{
	Use:   "set <key=value>... hub.yaml.state",
	Short: "Set or overwrite stack parameter(s) in state",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) < 2 {
			return errors.New("state param set expects <key=value>... <hub.yaml.state>")
		}
		assignments := args[:len(args)-1]
		statePaths := util.SplitPaths(args[len(args)-1])
		updated, err := state.SetStateParameters(statePaths, assignments, stateComponent, stateParamEnv, stateDryRun)
		if err != nil {
			return err
		}
		prefix := ""
		if stateDryRun {
			prefix = "[dry-run] "
		}
		for _, p := range updated {
			fmt.Printf("%sSet %s = `%s`\n", prefix, p.QName(), util.String(p.Value))
		}
		return nil
	},
}

var stateParamRmCmd = &cobra.Command{
	Use:     "rm <name-or-glob>... hub.yaml.state",
	Aliases: []string{"unset", "drop", "delete"},
	Short:   "Remove global or component-scoped parameter(s) from state",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) < 2 {
			return errors.New("state param rm expects <name-or-glob>... <hub.yaml.state>")
		}
		patterns := args[:len(args)-1]
		statePaths := util.SplitPaths(args[len(args)-1])
		removed, err := state.RemoveStateParameters(statePaths, patterns, stateComponent, stateAllComponents, stateDryRun)
		if err != nil {
			return err
		}
		prefix := ""
		if stateDryRun {
			prefix = "[dry-run] "
		}
		if len(removed) == 0 {
			fmt.Printf("%sNo matching parameters found in state.\n", prefix)
			return nil
		}
		for _, r := range removed {
			fmt.Printf("%sRemoved parameter `%s`\n", prefix, r)
		}
		return nil
	},
}

var stateParamPruneCmd = &cobra.Command{
	Use:   "prune -m hub.yaml.elaborate hub.yaml.state",
	Short: "Drop obsolete parameters from state that were removed from manifests",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 && len(args) != 2 {
			return errors.New("state param prune expects [-m hub.yaml.elaborate] <hub.yaml.state>")
		}
		var elaborateFiles []string
		stateIdx := 0
		if len(args) == 2 {
			elaborateFiles = util.SplitPaths(args[0])
			stateIdx = 1
		} else {
			elaborateFiles = util.SplitPaths(stateElaborate)
		}
		removed, err := state.PruneObsoleteStateParameters(
			util.SplitPaths(args[stateIdx]),
			elaborateFiles,
			stateIncludeComponents,
			stateDryRun,
		)
		if err != nil {
			return err
		}
		prefix := ""
		if stateDryRun {
			prefix = "[dry-run] "
		}
		if len(removed) == 0 {
			fmt.Printf("%sNo obsolete parameters found.\n", prefix)
			return nil
		}
		for _, r := range removed {
			fmt.Printf("%sPruned obsolete parameter `%s`\n", prefix, r)
		}
		return nil
	},
}

var stateOutputCmd = &cobra.Command{
	Use:     "output",
	Aliases: []string{"outputs"},
	Short:   "Inspect or drop component and stack outputs in state",
}

var stateOutputLsCmd = &cobra.Command{
	Use:     "ls hub.yaml.state",
	Aliases: []string{"list"},
	Short:   "List component and stack outputs stored in state",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 {
			return errors.New("state output ls expects one argument: <hub.yaml.state>")
		}
		files, errs := storage.Check(util.SplitPaths(args[0]), "state")
		if len(errs) > 0 {
			return fmt.Errorf("unable to check state files: %s", util.Errors2(errs...))
		}
		st, err := state.ParseState(files)
		if err != nil {
			return err
		}
		type outEntry struct {
			Component string `json:"component,omitempty" yaml:"component,omitempty"`
			Name      string `json:"name" yaml:"name"`
			Value     string `json:"value" yaml:"value"`
			Kind      string `json:"kind,omitempty" yaml:"kind,omitempty"`
		}
		var list []outEntry
		for _, comp := range st.Lifecycle.Order {
			if stateComponent != "" && comp != stateComponent {
				continue
			}
			step := st.Components[comp]
			if step == nil {
				continue
			}
			for _, o := range step.CapturedOutputs {
				val := util.MaybeMaskedValue(config.Trace, o.Name, util.String(o.Value))
				list = append(list, outEntry{
					Component: comp,
					Name:      o.Name,
					Value:     val,
					Kind:      o.Kind,
				})
			}
		}
		if stateFormatJSON || stateFormatYAML {
			b, err := state.FormatEntriesJSONOrYAML(list, stateFormatJSON)
			if err != nil {
				return err
			}
			_, _ = os.Stdout.Write(b)
			if stateFormatJSON {
				fmt.Println()
			}
			return nil
		}
		for _, e := range list {
			fmt.Printf("%s:%s = %s\n", e.Component, e.Name, e.Value)
		}
		return nil
	},
}

var stateOutputRmCmd = &cobra.Command{
	Use:     "rm <comp:name | name-or-glob>... hub.yaml.state",
	Aliases: []string{"unset", "drop", "delete"},
	Short:   "Remove matching output(s) from state",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) < 2 {
			return errors.New("state output rm expects <pattern>... <hub.yaml.state>")
		}
		removed, err := state.RemoveStateOutputs(util.SplitPaths(args[len(args)-1]), args[:len(args)-1], stateComponent, stateDryRun)
		if err != nil {
			return err
		}
		prefix := ""
		if stateDryRun {
			prefix = "[dry-run] "
		}
		if len(removed) == 0 {
			fmt.Printf("%sNo matching outputs found in state.\n", prefix)
			return nil
		}
		for _, r := range removed {
			fmt.Printf("%sRemoved output `%s`\n", prefix, r)
		}
		return nil
	},
}

var stateComponentCmd = &cobra.Command{
	Use:     "component",
	Aliases: []string{"components", "comp"},
	Short:   "Inspect or drop component entries in state",
}

var stateComponentLsCmd = &cobra.Command{
	Use:     "ls hub.yaml.state",
	Aliases: []string{"list"},
	Short:   "List components recorded in state",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) != 1 {
			return errors.New("state component ls expects one argument: <hub.yaml.state>")
		}
		files, errs := storage.Check(util.SplitPaths(args[0]), "state")
		if len(errs) > 0 {
			return fmt.Errorf("unable to check state files: %s", util.Errors2(errs...))
		}
		st, err := state.ParseState(files)
		if err != nil {
			return err
		}
		seen := make(map[string]bool)
		order := append([]string(nil), st.Lifecycle.Order...)
		for k := range st.Components {
			if !util.Contains(order, k) {
				order = append(order, k)
			}
		}
		for _, c := range order {
			if seen[c] {
				continue
			}
			seen[c] = true
			step := st.Components[c]
			if step == nil {
				continue
			}
			fmt.Printf("%-24s status=%-12s params=%-3d outputs=%-3d\n",
				c, step.Status, len(step.Parameters), len(step.CapturedOutputs))
		}
		return nil
	},
}

var stateComponentRmCmd = &cobra.Command{
	Use:     "rm <component>... hub.yaml.state",
	Aliases: []string{"drop", "delete"},
	Short:   "Remove retired component(s) completely from state",
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) < 2 {
			return errors.New("state component rm expects <component>... <hub.yaml.state>")
		}
		removed, err := state.RemoveStateComponents(util.SplitPaths(args[len(args)-1]), args[:len(args)-1], stateDryRun)
		if err != nil {
			return err
		}
		prefix := ""
		if stateDryRun {
			prefix = "[dry-run] "
		}
		if len(removed) == 0 {
			fmt.Printf("%sNo matching components found in state.\n", prefix)
			return nil
		}
		for _, r := range removed {
			fmt.Printf("%sRemoved component `%s`\n", prefix, r)
		}
		return nil
	},
}

func init() {
	stateMigrateCmd.Flags().StringVarP(&stateOutput, "output", "o", "", "Output state file path(s) (defaults to updating in place)")
	stateMigrateCmd.Flags().StringVarP(&stateElaborate, "elaborate", "m", "", "Optional hub.yaml.elaborate for manifest-assisted pruning")
	stateMigrateCmd.Flags().BoolVar(&stateDryRun, "dry-run", false, "Preview migration report without writing changes")
	stateMigrateCmd.Flags().BoolVar(&stateBackup, "backup", false, "Save a .v1.bak copy before overwriting local state file")
	stateMigrateCmd.Flags().BoolVar(&stateKeepUnmatched, "keep-unmatched", false, "Keep unattributed outputs that cannot be matched to a component")
	stateMigrateCmd.Flags().BoolVar(&stateKeepUndeclared, "keep-undeclared", false, "Keep component outputs not declared in component manifest")
	stateMigrateCmd.Flags().BoolVar(&stateKeepOrphans, "keep-orphans", false, "Keep components not present in elaborate manifest")

	stateValidateCmd.Flags().StringVarP(&stateElaborate, "elaborate", "m", "", "Optional hub.yaml.elaborate to validate against")
	stateValidateCmd.Flags().BoolVar(&stateFormatJSON, "json", false, "JSON output")

	stateEditCmd.Flags().StringVar(&stateEditor, "editor", "", "Editor command override (defaults to $VISUAL, $EDITOR, or vi)")

	stateParamLsCmd.Flags().StringVarP(&stateComponent, "component", "c", "", "Filter by component qualifier")
	stateParamLsCmd.Flags().StringVarP(&stateElaborate, "elaborate", "m", "", "Path to hub.yaml.elaborate to detect obsolete parameters")
	stateParamLsCmd.Flags().BoolVar(&stateObsoleteOnly, "obsolete", false, "Show only parameters absent from hub.yaml.elaborate")
	stateParamLsCmd.Flags().BoolVar(&stateFormatJSON, "json", false, "JSON output")
	stateParamLsCmd.Flags().BoolVar(&stateFormatYAML, "yaml", false, "YAML output")

	stateParamGetCmd.Flags().StringVarP(&stateComponent, "component", "c", "", "Component qualifier")

	stateParamSetCmd.Flags().StringVarP(&stateComponent, "component", "c", "", "Component qualifier")
	stateParamSetCmd.Flags().StringVar(&stateParamEnv, "env", "", "Optional environment variable binding")
	stateParamSetCmd.Flags().BoolVar(&stateDryRun, "dry-run", false, "Preview changes without writing")

	stateParamRmCmd.Flags().StringVarP(&stateComponent, "component", "c", "", "Component qualifier (empty matches global parameters)")
	stateParamRmCmd.Flags().BoolVar(&stateAllComponents, "all-components", false, "Remove matching parameter across global and all component scopes")
	stateParamRmCmd.Flags().BoolVar(&stateDryRun, "dry-run", false, "Preview changes without writing")

	stateParamPruneCmd.Flags().StringVarP(&stateElaborate, "elaborate", "m", "", "Path to hub.yaml.elaborate")
	stateParamPruneCmd.Flags().BoolVar(&stateIncludeComponents, "include-components", false, "Also prune obsolete parameters from per-component state")
	stateParamPruneCmd.Flags().BoolVar(&stateDryRun, "dry-run", false, "Preview changes without writing")

	stateOutputLsCmd.Flags().StringVarP(&stateComponent, "component", "c", "", "Filter by component")
	stateOutputLsCmd.Flags().BoolVar(&stateFormatJSON, "json", false, "JSON output")
	stateOutputLsCmd.Flags().BoolVar(&stateFormatYAML, "yaml", false, "YAML output")

	stateOutputRmCmd.Flags().StringVarP(&stateComponent, "component", "c", "", "Filter by component")
	stateOutputRmCmd.Flags().BoolVar(&stateDryRun, "dry-run", false, "Preview changes without writing")

	stateComponentRmCmd.Flags().BoolVar(&stateDryRun, "dry-run", false, "Preview changes without writing")

	stateParamCmd.AddCommand(stateParamLsCmd, stateParamGetCmd, stateParamSetCmd, stateParamRmCmd, stateParamPruneCmd)
	stateOutputCmd.AddCommand(stateOutputLsCmd, stateOutputRmCmd)
	stateComponentCmd.AddCommand(stateComponentLsCmd, stateComponentRmCmd)
	stateCmd.AddCommand(stateMigrateCmd, stateValidateCmd, stateEditCmd, stateParamCmd, stateOutputCmd, stateComponentCmd)
	RootCmd.AddCommand(stateCmd)
}
