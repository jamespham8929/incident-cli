package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jamespham/incident-cli/internal/timeline"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeLabels(t *testing.T) string {
	t.Helper()
	ev := func(source timeline.EventSource, cause bool) timeline.LabeledEvent {
		return timeline.LabeledEvent{ID: string(source), Source: source, Cause: cause}
	}
	doc := timeline.LabeledRuns{Schema: timeline.LabeledRunsSchema, Runs: []timeline.LabeledRun{
		{ID: "a", Group: "tuning", Events: []timeline.LabeledEvent{
			ev(timeline.SourceDeploy, false), ev(timeline.SourceDeploy, false), ev(timeline.SourceConfigChange, true)}},
		{ID: "b", Group: "held-out", Events: []timeline.LabeledEvent{ev(timeline.SourceDeploy, true)}},
	}}
	b, err := json.Marshal(doc)
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "labels.json")
	require.NoError(t, os.WriteFile(p, b, 0o600))
	return p
}

func TestPriorsFitWritesWhatInvestigateReads(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	out := filepath.Join(t.TempDir(), "priors.json")
	text, err := executeCommand(t, "priors", "fit", "--labels", writeLabels(t), "--groups", "tuning", "--out", out)
	require.NoError(t, err)
	assert.Contains(t, text, "Fitted 1 runs (groups tuning) with strength 10.")
	// Two deploys that were not the cause: Beta(9, 1) becomes Beta(9, 3).
	assert.Contains(t, text, "deploy         0.900     2           0       0.750")
	assert.Contains(t, text, "keep the built-in prior: alert, chaos, external, feature_flag, infra, metric_anomaly, scaling.")

	var file timeline.PriorsFile
	b, err := os.ReadFile(out)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &file))
	assert.Equal(t, timeline.PriorsSchema, file.Schema)
	assert.Equal(t, []string{"tuning"}, file.Fit.Groups)
	assert.Equal(t, 1, file.Fit.Runs)

	doc := investigateJSON(t, "--top", "0", "--priors", out)
	seen := map[string]float64{}
	for _, c := range doc.Causes {
		for _, e := range doc.Events {
			if e.ID == c.EventID {
				seen[e.Source] = c.Components.TypePrior
			}
		}
	}
	assert.Equal(t, 0.75, seen["deploy"], "investigate uses the learned prior")
	assert.Equal(t, 0.8636, seen["config_change"])
	assert.Equal(t, 0.6, seen["scaling"], "a source the fit did not see keeps the built-in prior")
}

func TestPriorsFitRejectsBadFlags(t *testing.T) {
	labels := writeLabels(t)
	cases := map[string]struct {
		args []string
		want string
	}{
		"no labels":     {[]string{"priors", "fit"}, "--labels is required"},
		"unknown group": {[]string{"priors", "fit", "--labels", labels, "--groups", "heldout"}, `no run is in group "heldout"`},
		"bad strength":  {[]string{"priors", "fit", "--labels", labels, "--strength", "0"}, "strength must be a positive number"},
		"missing file":  {[]string{"priors", "fit", "--labels", filepath.Join(t.TempDir(), "nope.json")}, "no such file"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := executeCommand(t, tc.args...)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestInvestigateRejectsABadPriorsFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := filepath.Join(t.TempDir(), "priors.json")
	require.NoError(t, os.WriteFile(p, []byte(`{"schema":"`+timeline.PriorsSchema+`","priors":{"deploy":2}}`), 0o600))
	_, err := executeCommand(t, "investigate", "--service", "checkout",
		"--events", filepath.Join("..", "testdata", "incident-example.json"), "--priors", p)
	assert.ErrorContains(t, err, "loading type priors")
}
