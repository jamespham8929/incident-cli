package cmd

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/jamespham/incident-cli/internal/timeline"
	"github.com/spf13/cobra"
)

func newPriorsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "priors",
		Short: "Learn the event type priors from incidents whose cause is known",
	}
	cmd.AddCommand(newPriorsFitCmd())
	return cmd
}

func newPriorsFitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "fit",
		Short: "Update the built-in type priors with labeled runs",
		Long: `fit reads incidents whose cause is known, and updates the built-in prior
of each event type with them (a Beta-Binomial update). Each labeled
candidate of a type counts once, as a cause or not. --strength says how many
candidates the built-in prior is worth. Pass the file from --out to
investigate --priors.

platform-mcp's incident gym writes labeled runs with gym replay --labels.`,
		RunE: runPriorsFit,
	}
	cmd.Flags().String("labels", "", "Labeled runs JSON ("+timeline.LabeledRunsSchema+")")
	cmd.Flags().StringSlice("groups", nil, "Fit only the runs in these groups (default: every run)")
	cmd.Flags().Float64("strength", 10, "How many labeled candidates the built-in prior is worth")
	cmd.Flags().String("out", "", "Write the learned priors here, for investigate --priors")
	return cmd
}

func runPriorsFit(cmd *cobra.Command, _ []string) error {
	labels, _ := cmd.Flags().GetString("labels")
	groups, _ := cmd.Flags().GetStringSlice("groups")
	strength, _ := cmd.Flags().GetFloat64("strength")
	out, _ := cmd.Flags().GetString("out")
	if labels == "" {
		return fmt.Errorf("--labels is required")
	}
	lr, err := timeline.LoadLabeledRuns(labels)
	if err != nil {
		return err
	}
	runs, err := timeline.FilterRuns(lr.Runs, groups)
	if err != nil {
		return err
	}
	base := timeline.DefaultTypePriors()
	fits, err := timeline.FitPriors(runs, base, strength)
	if err != nil {
		return err
	}

	which := "every group"
	if len(groups) > 0 {
		which = "groups " + strings.Join(groups, ", ")
	}
	fmt.Printf("Fitted %d runs (%s) with strength %g.\n\n", len(runs), which, strength)
	tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "source\tbuilt-in\tcandidates\tcauses\tlearned\t90% range")
	fitted := map[timeline.EventSource]bool{}
	for _, f := range fits {
		fitted[f.Source] = true
		fmt.Fprintf(tw, "%s\t%.3f\t%d\t%d\t%.3f\t%.3f to %.3f\n",
			f.Source, f.Base, f.Events, f.Causes, f.Learned, f.Low, f.High)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	var kept []string
	for s := range base {
		if !fitted[s] {
			kept = append(kept, string(s))
		}
	}
	sort.Strings(kept)
	if len(kept) > 0 {
		fmt.Printf("\nNot in the runs, so they keep the built-in prior: %s.\n", strings.Join(kept, ", "))
		fmt.Println("The built-in priors are rough ranks, not rates. A learned prior is a rate on these runs.")
		fmt.Println("So a file that mixes both can put types in an order the runs never showed.")
	}

	if out == "" {
		return nil
	}
	file := timeline.NewPriorsFile(fits, timeline.FitInfo{Strength: strength, Runs: len(runs), Groups: groups})
	b, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("\nWrote %s.\n", out)
	return nil
}
