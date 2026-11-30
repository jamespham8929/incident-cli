package timeline

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// DependencyLister is what the cascade pass needs from a graph: the services
// one service calls directly. DependencyGraph implements it.
type DependencyLister interface {
	DependsOn(service string) []string
}

// A failure spreads up the call chain. When inventory slows down, checkout
// slows down because it waits on inventory, and frontend slows down because
// it waits on checkout. All three show a metric anomaly, in the same minute.
// Ranked on their own, the paged service's symptoms win, because they are on
// the paged service, and the real cause loses, because it is furthest away.
//
// The cascade pass reads the anomalies against the dependency graph. It
// starts at the paged service and follows its dependencies, as long as each
// one is broken too. A broken service whose own dependencies are fine, or
// broke later, is the frontier, where the failure starts. Then:
//
//   - Events on a frontier service get full service relevance. The chain of
//     broken services between it and the page shows it matters.
//   - Events on a broken service that a dependency explains are scaled down.
//     That includes the paged service's own symptoms and its own deploys.
//   - A frontier anomaly that a change on the same service explains, because
//     the change came first, is scaled down, so the change ranks above it.
//   - A change that came after its service's anomalies started is scaled
//     down. It did not cause them.
//   - A load anomaly, such as a traffic drop, is scaled down. It describes
//     traffic, not a fault, and it never marks a service as broken.
//
// A caller measures each call, so a fault in the caller's own network shows
// up as a slow or failing dependency. When a query says it is the callers'
// view of another query, the pass compares the two sides of each hop. A
// service that adds a share of the shift on the hop in from its callers, and
// on the hop out to a dependency, is where the failure starts. The walk stops
// there, and the dependency's caller-side anomalies are scaled down.
//
// The pass needs a graph and a health anomaly on the paged service. Without
// either, the ranking is unchanged. See ADR 0006 and ADR 0007.
type cascade struct {
	onset       map[string]time.Time
	reached     map[string]bool
	parent      map[string]string
	frontier    map[string]bool
	explainedBy map[string]string
	page        string

	hops map[string]map[string]hop // measure, then service
	// adds names the measure a service adds on both sides of itself.
	adds map[string]string
	// measuredBy names the service whose own shift makes a dependency look
	// broken.
	measuredBy map[string]string
	share      float64
}

// hop compares one service's two sides for one measure. caller is the shift
// its callers see when they call it. server is the shift in its own handlers.
type hop struct {
	caller, server float64
	seen           bool
}

// addsShare reports whether the hop adds at least share of the shift its
// callers see. That part comes from somewhere between the callers and the
// service's handlers.
func (h hop) addsShare(share float64) bool {
	if !h.seen || h.caller == 0 || share <= 0 {
		return false
	}
	return (h.caller-h.server)/h.caller >= share
}

// hopsFrom pairs each caller-side anomaly with the same service's own side.
// A service with no anomaly on its own side counts as no shift there.
func hopsFrom(events []Event, before time.Time) map[string]map[string]hop {
	own := map[string]map[string]float64{}
	for _, e := range events {
		if !isHealthAnomaly(e) || e.Timestamp.After(before) {
			continue
		}
		if d, ok := anomalyShift(e); ok {
			q := e.Metadata["query"]
			if own[q] == nil {
				own[q] = map[string]float64{}
			}
			own[q][e.Service] = d
		}
	}
	hops := map[string]map[string]hop{}
	for _, e := range events {
		measure := e.Metadata["caller_view_of"]
		if measure == "" || !isHealthAnomaly(e) || e.Timestamp.After(before) {
			continue
		}
		if d, ok := anomalyShift(e); ok {
			if hops[measure] == nil {
				hops[measure] = map[string]hop{}
			}
			hops[measure][e.Service] = hop{caller: d, server: own[measure][e.Service], seen: true}
		}
	}
	return hops
}

// addsOnBothSides returns the measure for which s adds a share of the shift
// on the hop in from its callers and on the hop out to dep. Then the fault is
// in s, and dep only looks broken because s is the one measuring it.
func (cs *cascade) addsOnBothSides(s, dep string) (string, bool) {
	measures := make([]string, 0, len(cs.hops))
	for m := range cs.hops {
		measures = append(measures, m)
	}
	sort.Strings(measures)
	for _, m := range measures {
		if cs.hops[m][s].addsShare(cs.share) && cs.hops[m][dep].addsShare(cs.share) {
			return m, true
		}
	}
	return "", false
}

func isHealthAnomaly(e Event) bool {
	return e.Source == SourceMetricAnomaly && e.Metadata["kind"] != AnomalyKindLoad
}

func isLoadAnomaly(e Event) bool {
	return e.Source == SourceMetricAnomaly && e.Metadata["kind"] == AnomalyKindLoad
}

// isChange reports whether an event changed the system, as opposed to
// observing it.
func isChange(e Event) bool {
	switch e.Source {
	case SourceDeploy, SourceConfigChange, SourceFeatureFlag, SourceScaling, SourceInfra, SourceChaos:
		return true
	}
	return false
}

// findCascade maps which broken services connect to the page. It returns nil
// when the paged service shows no health anomaly. share is the part of a
// shift a service must add on both sides of itself to stop the walk.
func findCascade(inc Incident, events []Event, deps DependencyLister, slack time.Duration, share float64) *cascade {
	cs := &cascade{
		onset: map[string]time.Time{}, reached: map[string]bool{}, parent: map[string]string{},
		frontier: map[string]bool{}, explainedBy: map[string]string{}, page: inc.Service,
		hops: hopsFrom(events, inc.DetectedAt), adds: map[string]string{}, measuredBy: map[string]string{},
		share: share,
	}
	for _, e := range events {
		if !isHealthAnomaly(e) || e.Service == "" || e.Timestamp.After(inc.DetectedAt) {
			continue
		}
		if t, ok := cs.onset[e.Service]; !ok || e.Timestamp.Before(t) {
			cs.onset[e.Service] = e.Timestamp
		}
	}
	if _, ok := cs.onset[inc.Service]; !ok {
		return nil
	}

	// Walk from the page through dependencies that broke too, and no later
	// than the service that calls them, give or take the slack. A dependency
	// that broke later cannot explain its caller. It may even be a victim of
	// its caller, such as a retry storm.
	cs.reached[inc.Service] = true
	order := []string{inc.Service}
	for i := 0; i < len(order); i++ {
		s := order[i]
		for _, dep := range deps.DependsOn(s) {
			t, broken := cs.onset[dep]
			if !broken || cs.reached[dep] || t.After(cs.onset[s].Add(slack)) {
				continue
			}
			if m, ok := cs.addsOnBothSides(s, dep); ok {
				cs.adds[s] = m
				cs.measuredBy[dep] = s
				continue
			}
			cs.reached[dep] = true
			cs.parent[dep] = s
			order = append(order, dep)
		}
	}

	// A reached dependency explains the service that calls it. Anomalies come
	// in steps, so a cascade can look a step late, which is what the slack
	// allows for.
	for _, s := range order {
		for _, dep := range deps.DependsOn(s) {
			if cs.reached[dep] && cs.parent[dep] == s {
				cs.explainedBy[s] = dep
				break
			}
		}
		if _, ok := cs.explainedBy[s]; !ok {
			cs.frontier[s] = true
		}
	}
	return cs
}

// path names the broken services from the page to s.
func (cs *cascade) path(s string) []string {
	var rev []string
	for cur := s; ; cur = cs.parent[cur] {
		rev = append(rev, cur)
		if cur == cs.page {
			break
		}
	}
	out := make([]string, len(rev))
	for i, v := range rev {
		out[len(rev)-1-i] = v
	}
	return out
}

func (cs *cascade) relation(s string) string {
	p := cs.path(s)
	var out string
	if len(p) == 1 {
		out = fmt.Sprintf("%s broke, and no dependency of it did", s)
	} else {
		out = fmt.Sprintf("anomalies run from %s to %s, where the failure starts", strings.Join(p[:len(p)-1], " through "), s)
	}
	if m, ok := cs.adds[s]; ok {
		out += fmt.Sprintf(", and %s adds to %s on both sides of itself", s, m)
	}
	return out
}

// apply rescores the candidates. factor is what an explained event's score is
// multiplied by.
func (cs *cascade) apply(candidates []Candidate, factor float64, wService, wType, wMag float64) {
	for i := range candidates {
		cand := &candidates[i]
		e := cand.Event
		comp := &cand.Components
		var reasons []string

		if isLoadAnomaly(e) {
			comp.Cascade *= factor
			reasons = append(reasons, "a traffic shift describes load, not a fault")
		}
		if cs.frontier[e.Service] && cs.reached[e.Service] {
			comp.Service = 1
			comp.ServiceRelation = cs.relation(e.Service)
			comp.Relevance = wService*comp.Service + wType*comp.TypePrior + wMag*comp.Magnitude
			if isHealthAnomaly(e) {
				if change, ok := latestChangeBefore(candidates, e.Service, e.Timestamp); ok {
					comp.Cascade *= factor
					reasons = append(reasons, fmt.Sprintf("explained by %s, which came first", change.ID))
				}
			}
		} else if by, ok := cs.explainedBy[e.Service]; ok {
			comp.Cascade *= factor
			reasons = append(reasons, fmt.Sprintf("explained by anomalies on %s, which %s calls", by, e.Service))
		} else if by, ok := cs.measuredBy[e.Service]; ok && !cs.reached[e.Service] && e.Metadata["caller_view_of"] != "" {
			comp.Cascade *= factor
			reasons = append(reasons, fmt.Sprintf("measured by %s, which adds this shift itself", by))
		}
		if isChange(e) && cs.reached[e.Service] && e.Timestamp.After(cs.onset[e.Service]) {
			comp.Cascade *= factor
			reasons = append(reasons, fmt.Sprintf("came after the anomalies on %s started", e.Service))
		}
		comp.CascadeReason = strings.Join(reasons, ", and ")
		cand.Score = comp.Temporal * comp.Relevance * comp.Cascade
	}
}

func latestChangeBefore(candidates []Candidate, service string, t time.Time) (Event, bool) {
	var best Event
	found := false
	for _, c := range candidates {
		e := c.Event
		if e.Service != service || !isChange(e) || e.Timestamp.After(t) {
			continue
		}
		if !found || e.Timestamp.After(best.Timestamp) {
			best, found = e, true
		}
	}
	return best, found
}
