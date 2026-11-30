package timeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"slices"
	"sort"
)

// LabeledRunsSchema names the labeled runs format. platform-mcp's incident
// gym writes it, and FitPriors reads it.
const LabeledRunsSchema = "incident-cli/labeled-runs/v1"

// PriorsSchema names the priors file format that --priors reads.
const PriorsSchema = "incident-cli/priors/v1"

// errNoLabels is returned when a fit has nothing to learn from.
var errNoLabels = errors.New("the runs have no candidate events")

// LabeledRuns is a set of incidents whose cause is known.
type LabeledRuns struct {
	Schema string       `json:"schema"`
	Runs   []LabeledRun `json:"runs"`
}

// LabeledRun is one incident. Events lists every candidate the ranking saw,
// and Cause marks the ones that caused the incident.
type LabeledRun struct {
	ID string `json:"id"`
	// Group lets a fit use some runs and leave the rest out for testing.
	Group  string         `json:"group,omitempty"`
	Events []LabeledEvent `json:"events"`
}

// LabeledEvent is one candidate in a labeled run.
type LabeledEvent struct {
	ID      string      `json:"id"`
	Source  EventSource `json:"source"`
	Service string      `json:"service,omitempty"`
	Cause   bool        `json:"cause"`
}

// LoadLabeledRuns reads and checks a labeled runs file.
func LoadLabeledRuns(path string) (LabeledRuns, error) {
	var lr LabeledRuns
	b, err := os.ReadFile(path)
	if err != nil {
		return lr, err
	}
	if err := json.Unmarshal(b, &lr); err != nil {
		return lr, fmt.Errorf("%s: %w", path, err)
	}
	if lr.Schema != LabeledRunsSchema {
		return lr, fmt.Errorf("%s: schema is %q, want %q", path, lr.Schema, LabeledRunsSchema)
	}
	if len(lr.Runs) == 0 {
		return lr, fmt.Errorf("%s: no runs", path)
	}
	seen := map[string]bool{}
	for _, r := range lr.Runs {
		if r.ID == "" {
			return lr, fmt.Errorf("%s: a run has no id", path)
		}
		if seen[r.ID] {
			return lr, fmt.Errorf("%s: run %q is in the file twice", path, r.ID)
		}
		seen[r.ID] = true
		for _, e := range r.Events {
			if _, ok := defaultTypePriors[e.Source]; !ok {
				return lr, fmt.Errorf("%s: run %q has an event with unknown source %q", path, r.ID, e.Source)
			}
		}
	}
	return lr, nil
}

// DefaultTypePriors returns a copy of the built-in priors.
func DefaultTypePriors() map[EventSource]float64 {
	out := make(map[EventSource]float64, len(defaultTypePriors))
	for s, p := range defaultTypePriors {
		out[s] = p
	}
	return out
}

// PriorFit is the update for one event source.
type PriorFit struct {
	Source EventSource `json:"source"`
	// Base is the prior before the update.
	Base float64 `json:"base"`
	// Events counts the labeled candidates of this source, and Causes counts
	// the ones that caused their incident.
	Events int `json:"events"`
	Causes int `json:"causes"`
	// Learned is the mean after the update. Low and High bound the central
	// 90% of the belief after it.
	Learned float64 `json:"learned"`
	Low     float64 `json:"low"`
	High    float64 `json:"high"`
}

// FitPriors updates each base prior with the labeled candidates.
//
// A prior p becomes a Beta(strength*p, strength*(1-p)) belief. So strength
// is how many labeled candidates the base prior is worth. Each candidate of
// that source then adds one to the first count if it was the cause, and one
// to the second if it was not. The learned prior is the mean of the result.
//
// The unit is the candidate, because the prior scores one candidate at a
// time. Sources with no labeled candidates are left out of the result, and
// keep their base prior.
func FitPriors(runs []LabeledRun, base map[EventSource]float64, strength float64) ([]PriorFit, error) {
	if strength <= 0 || math.IsNaN(strength) || math.IsInf(strength, 0) {
		return nil, fmt.Errorf("strength must be a positive number, not %v", strength)
	}
	events := map[EventSource]int{}
	causes := map[EventSource]int{}
	for _, r := range runs {
		for _, e := range r.Events {
			events[e.Source]++
			if e.Cause {
				causes[e.Source]++
			}
		}
	}
	if len(events) == 0 {
		return nil, errNoLabels
	}
	var fits []PriorFit
	for s, n := range events {
		p, ok := base[s]
		if !ok {
			return nil, fmt.Errorf("no base prior for source %q", s)
		}
		if p <= 0 || p >= 1 {
			return nil, fmt.Errorf("the base prior for %q is %v, but it must be between 0 and 1", s, p)
		}
		// The conversions stop arm64 from fusing a multiply and an add, so
		// the result is the same on every machine.
		a := float64(strength*p) + float64(causes[s])
		b := float64(strength*(1-p)) + float64(n-causes[s])
		fits = append(fits, PriorFit{
			Source: s, Base: p, Events: n, Causes: causes[s],
			Learned: a / (a + b),
			Low:     betaQuantile(a, b, 0.05),
			High:    betaQuantile(a, b, 0.95),
		})
	}
	sort.Slice(fits, func(i, j int) bool { return fits[i].Source < fits[j].Source })
	return fits, nil
}

// PriorsFile is what --priors reads. Priors holds the sources to override.
// Fit says how they were learned. The loader does not use it.
type PriorsFile struct {
	Schema string                  `json:"schema"`
	Priors map[EventSource]float64 `json:"priors"`
	Fit    *FitInfo                `json:"fit,omitempty"`
}

// FitInfo records the inputs of a fit, so a priors file can be checked.
type FitInfo struct {
	Strength float64    `json:"strength"`
	Runs     int        `json:"runs"`
	Groups   []string   `json:"groups,omitempty"`
	Sources  []PriorFit `json:"sources"`
}

// NewPriorsFile builds a priors file from a fit. It rounds every number to
// four places. More digits would claim a precision the runs do not have, and
// the last digits of the range can differ between machines.
func NewPriorsFile(fits []PriorFit, info FitInfo) PriorsFile {
	f := PriorsFile{Schema: PriorsSchema, Priors: map[EventSource]float64{}}
	rounded := make([]PriorFit, len(fits))
	for i, fit := range fits {
		fit.Learned, fit.Low, fit.High = round4(fit.Learned), round4(fit.Low), round4(fit.High)
		rounded[i] = fit
		f.Priors[fit.Source] = fit.Learned
	}
	info.Sources = rounded
	f.Fit = &info
	return f
}

func round4(x float64) float64 { return math.Round(x*1e4) / 1e4 }

// LoadPriors reads a priors file and returns the built-in priors with the
// file's values in place of theirs.
func LoadPriors(path string) (map[EventSource]float64, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f PriorsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Schema != PriorsSchema {
		return nil, fmt.Errorf("%s: schema is %q, want %q", path, f.Schema, PriorsSchema)
	}
	if len(f.Priors) == 0 {
		return nil, fmt.Errorf("%s: no priors", path)
	}
	out := DefaultTypePriors()
	for s, p := range f.Priors {
		if _, ok := out[s]; !ok {
			return nil, fmt.Errorf("%s: unknown source %q", path, s)
		}
		if math.IsNaN(p) || p < 0 || p > 1 {
			return nil, fmt.Errorf("%s: the prior for %q is %v, but it must be from 0 to 1", path, s, p)
		}
		out[s] = p
	}
	return out, nil
}

// FilterRuns keeps the runs in the given groups. No groups keeps every run.
// It fails on a group that no run is in, because that is usually a typo.
func FilterRuns(runs []LabeledRun, groups []string) ([]LabeledRun, error) {
	if len(groups) == 0 {
		return runs, nil
	}
	var out []LabeledRun
	found := map[string]bool{}
	for _, r := range runs {
		if slices.Contains(groups, r.Group) {
			out = append(out, r)
			found[r.Group] = true
		}
	}
	for _, g := range groups {
		if !found[g] {
			return nil, fmt.Errorf("no run is in group %q", g)
		}
	}
	return out, nil
}

// betaQuantile returns x such that a Beta(a, b) variable is below x with
// probability p. It bisects the regularized incomplete beta function, which
// is monotone in x. Sixty steps give about 1e-18 precision.
func betaQuantile(a, b, p float64) float64 {
	lo, hi := 0.0, 1.0
	for i := 0; i < 60; i++ {
		mid := (lo + hi) / 2
		if betaInc(a, b, mid) < p {
			lo = mid
		} else {
			hi = mid
		}
	}
	return (lo + hi) / 2
}

// betaInc is the regularized incomplete beta function I_x(a, b), from the
// continued fraction in Numerical Recipes (section 6.4).
func betaInc(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	la, _ := math.Lgamma(a)
	lb, _ := math.Lgamma(b)
	lab, _ := math.Lgamma(a + b)
	front := math.Exp(lab - la - lb + a*math.Log(x) + b*math.Log(1-x))
	// The fraction converges fast below this point. Above it, use the
	// symmetry I_x(a, b) = 1 - I_(1-x)(b, a).
	if x < (a+1)/(a+b+2) {
		return front * betaFraction(a, b, x) / a
	}
	return 1 - front*betaFraction(b, a, 1-x)/b
}

func betaFraction(a, b, x float64) float64 {
	const tiny = 1e-300
	qab, qap, qam := a+b, a+1, a-1
	c, d := 1.0, 1-qab*x/qap
	if math.Abs(d) < tiny {
		d = tiny
	}
	d = 1 / d
	h := d
	for m := 1; m <= 300; m++ {
		fm := float64(m)
		m2 := 2 * fm
		aa := fm * (b - fm) * x / ((qam + m2) * (a + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		h *= d * c
		aa = -(a + fm) * (qab + fm) * x / ((a + m2) * (qap + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < 1e-15 {
			break
		}
	}
	return h
}
