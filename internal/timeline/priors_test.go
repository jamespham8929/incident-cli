package timeline

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBetaIncMatchesClosedForms(t *testing.T) {
	for _, x := range []float64{0.01, 0.1, 0.3, 0.5, 0.7, 0.9, 0.99} {
		assert.InDelta(t, x, betaInc(1, 1, x), 1e-12, "uniform at %v", x)
		assert.InDelta(t, x*x*x, betaInc(3, 1, x), 1e-12, "x^a at %v", x)
		assert.InDelta(t, 1-math.Pow(1-x, 4), betaInc(1, 4, x), 1e-12, "1-(1-x)^b at %v", x)
		// I_x(2, 3) is the chance of at least 2 successes in 4 tries.
		want := 6*x*x*(1-x)*(1-x) + 4*x*x*x*(1-x) + x*x*x*x
		assert.InDelta(t, want, betaInc(2, 3, x), 1e-12, "I_x(2,3) at %v", x)
	}
	assert.InDelta(t, 0.5, betaInc(7.5, 7.5, 0.5), 1e-12, "a symmetric beta has its median at 0.5")
	assert.Equal(t, 0.0, betaInc(2, 3, 0))
	assert.Equal(t, 1.0, betaInc(2, 3, 1))
}

func TestBetaQuantileInvertsBetaInc(t *testing.T) {
	for _, ab := range [][2]float64{{1, 1}, {2, 3}, {9.5, 3.5}, {3, 112}, {40, 160}} {
		for _, p := range []float64{0.05, 0.5, 0.95} {
			x := betaQuantile(ab[0], ab[1], p)
			assert.InDelta(t, p, betaInc(ab[0], ab[1], x), 1e-9, "a=%v b=%v p=%v", ab[0], ab[1], p)
		}
	}
	// Beta(1, 9) has the closed form 1 - (1-p)^(1/9).
	assert.InDelta(t, 1-math.Pow(0.95, 1.0/9), betaQuantile(1, 9, 0.05), 1e-12)
}

func run(id, group string, events ...LabeledEvent) LabeledRun {
	return LabeledRun{ID: id, Group: group, Events: events}
}

func cand(source EventSource, cause bool) LabeledEvent {
	return LabeledEvent{ID: string(source), Source: source, Cause: cause}
}

func TestFitPriorsCountsCandidates(t *testing.T) {
	base := map[EventSource]float64{SourceDeploy: 0.5, SourceFeatureFlag: 0.8, SourceInfra: 0.7}
	runs := []LabeledRun{
		run("a", "", cand(SourceDeploy, true), cand(SourceDeploy, false), cand(SourceFeatureFlag, false)),
		run("b", "", cand(SourceDeploy, false)),
	}
	fits, err := FitPriors(runs, base, 2)
	require.NoError(t, err)
	require.Len(t, fits, 2, "infra has no candidates, so it keeps its base prior")

	deploy, flag := fits[0], fits[1]
	assert.Equal(t, SourceDeploy, deploy.Source)
	assert.Equal(t, 3, deploy.Events)
	assert.Equal(t, 1, deploy.Causes)
	// Beta(1, 1) plus 1 cause and 2 others is Beta(2, 3), with mean 0.4.
	assert.InDelta(t, 0.4, deploy.Learned, 1e-12)
	assert.Equal(t, SourceFeatureFlag, flag.Source)
	// Beta(1.6, 0.4) plus 1 other is Beta(1.6, 1.4).
	assert.InDelta(t, 1.6/3, flag.Learned, 1e-12)
	for _, f := range fits {
		assert.Less(t, f.Low, f.Learned)
		assert.Greater(t, f.High, f.Learned)
	}
}

func TestFitPriorsNarrowsWithMoreData(t *testing.T) {
	base := map[EventSource]float64{SourceDeploy: 0.9}
	few := []LabeledRun{run("a", "", cand(SourceDeploy, true), cand(SourceDeploy, false), cand(SourceDeploy, false), cand(SourceDeploy, false))}
	var events []LabeledEvent
	for i := 0; i < 100; i++ {
		events = append(events, few[0].Events...)
	}
	many := []LabeledRun{run("a", "", events...)}

	f1, err := FitPriors(few, base, 10)
	require.NoError(t, err)
	f2, err := FitPriors(many, base, 10)
	require.NoError(t, err)
	assert.Less(t, f2[0].High-f2[0].Low, f1[0].High-f1[0].Low, "more candidates, narrower range")
	assert.InDelta(t, 0.25, f2[0].Learned, 0.02, "with enough data the rate wins over the base prior")
	assert.Greater(t, f1[0].Learned, 0.5, "with four candidates the base prior still counts for most")
}

func TestFitPriorsRejectsBadInput(t *testing.T) {
	base := map[EventSource]float64{SourceDeploy: 0.9, SourceChaos: 1}
	runs := []LabeledRun{run("a", "", cand(SourceDeploy, true))}
	for _, s := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		_, err := FitPriors(runs, base, s)
		assert.ErrorContains(t, err, "strength", "strength %v", s)
	}
	_, err := FitPriors([]LabeledRun{run("a", "")}, base, 10)
	assert.ErrorIs(t, err, errNoLabels)
	_, err = FitPriors([]LabeledRun{run("a", "", cand(SourceChaos, true))}, base, 10)
	assert.ErrorContains(t, err, "between 0 and 1")
	_, err = FitPriors([]LabeledRun{run("a", "", cand(SourceAlert, true))}, base, 10)
	assert.ErrorContains(t, err, "no base prior")
}

func writeJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	p := filepath.Join(t.TempDir(), "f.json")
	require.NoError(t, os.WriteFile(p, b, 0o600))
	return p
}

func TestLoadLabeledRuns(t *testing.T) {
	good := LabeledRuns{Schema: LabeledRunsSchema, Runs: []LabeledRun{run("a", "tuning", cand(SourceDeploy, true))}}
	lr, err := LoadLabeledRuns(writeJSON(t, good))
	require.NoError(t, err)
	assert.Equal(t, good, lr)

	cases := map[string]struct {
		doc  any
		want string
	}{
		"bad schema":     {LabeledRuns{Schema: "v0", Runs: good.Runs}, "schema"},
		"no runs":        {LabeledRuns{Schema: LabeledRunsSchema}, "no runs"},
		"no id":          {LabeledRuns{Schema: LabeledRunsSchema, Runs: []LabeledRun{run("", "")}}, "no id"},
		"twice":          {LabeledRuns{Schema: LabeledRunsSchema, Runs: []LabeledRun{run("a", ""), run("a", "")}}, "twice"},
		"unknown source": {LabeledRuns{Schema: LabeledRunsSchema, Runs: []LabeledRun{run("a", "", cand("rumor", true))}}, `unknown source "rumor"`},
		"not json":       {"[", "cannot unmarshal"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := LoadLabeledRuns(writeJSON(t, tc.doc))
			assert.ErrorContains(t, err, tc.want)
		})
	}
}

func TestFilterRuns(t *testing.T) {
	runs := []LabeledRun{run("a", "tuning"), run("b", "held-out"), run("c", "held-out-2")}
	all, err := FilterRuns(runs, nil)
	require.NoError(t, err)
	assert.Len(t, all, 3)
	some, err := FilterRuns(runs, []string{"tuning", "held-out"})
	require.NoError(t, err)
	assert.Equal(t, []LabeledRun{runs[0], runs[1]}, some)
	_, err = FilterRuns(runs, []string{"heldout"})
	assert.ErrorContains(t, err, `no run is in group "heldout"`)
}

func TestPriorsFileRoundTrip(t *testing.T) {
	fits, err := FitPriors([]LabeledRun{run("a", "", cand(SourceDeploy, false), cand(SourceMetricAnomaly, true))},
		DefaultTypePriors(), 10)
	require.NoError(t, err)
	path := writeJSON(t, NewPriorsFile(fits, FitInfo{Strength: 10, Runs: 1}))

	priors, err := LoadPriors(path)
	require.NoError(t, err)
	assert.Equal(t, 0.8182, priors[SourceDeploy], "9/11, rounded to four places")
	assert.Equal(t, 0.5909, priors[SourceMetricAnomaly], "6.5/11, rounded to four places")
	assert.Equal(t, defaultTypePriors[SourceFeatureFlag], priors[SourceFeatureFlag], "a source the file leaves out keeps the built-in prior")
	assert.Equal(t, 0.90, defaultTypePriors[SourceDeploy], "loading must not change the built-in priors")
}

func TestLoadPriorsRejectsBadFiles(t *testing.T) {
	cases := map[string]struct {
		doc  any
		want string
	}{
		"bad schema":     {PriorsFile{Schema: "v0", Priors: map[EventSource]float64{SourceDeploy: 0.5}}, "schema"},
		"empty":          {PriorsFile{Schema: PriorsSchema}, "no priors"},
		"unknown source": {PriorsFile{Schema: PriorsSchema, Priors: map[EventSource]float64{"rumor": 0.5}}, `unknown source "rumor"`},
		"above one":      {PriorsFile{Schema: PriorsSchema, Priors: map[EventSource]float64{SourceDeploy: 1.5}}, "from 0 to 1"},
		"below zero":     {PriorsFile{Schema: PriorsSchema, Priors: map[EventSource]float64{SourceDeploy: -0.1}}, "from 0 to 1"},
		"not json":       {"{", "cannot unmarshal"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := LoadPriors(writeJSON(t, tc.doc))
			assert.ErrorContains(t, err, tc.want)
		})
	}
	_, err := LoadPriors(filepath.Join(t.TempDir(), "missing.json"))
	assert.Error(t, err)
}

func TestLearnedPriorsChangeTheRanking(t *testing.T) {
	at := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	inc := Incident{ID: "i", Service: "checkout", DetectedAt: at}
	events := []Event{
		{ID: "deploy", Source: SourceDeploy, Service: "checkout", Timestamp: at.Add(-5 * time.Minute)},
		{ID: "flag", Source: SourceFeatureFlag, Service: "checkout", Timestamp: at.Add(-5 * time.Minute)},
	}
	top := func(priors map[EventSource]float64) string {
		cfg := DefaultConfig()
		cfg.TypePriors = priors
		return NewCorrelator(cfg).Rank(inc, events)[0].Event.ID
	}
	assert.Equal(t, "deploy", top(nil))

	path := writeJSON(t, PriorsFile{Schema: PriorsSchema, Priors: map[EventSource]float64{SourceDeploy: 0.2}})
	priors, err := LoadPriors(path)
	require.NoError(t, err)
	assert.Equal(t, "flag", top(priors))
}
