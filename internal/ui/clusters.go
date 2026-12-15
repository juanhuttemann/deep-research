package ui

import (
	"slices"

	"github.com/juanhuttemann/deep-research/internal/agent"
	"github.com/juanhuttemann/deep-research/internal/tools"
)

// SourceClusters says how many distinct sites or owners
// (tools.SourceCluster) the claims and the approved answer rest on. A
// supported verdict says a fetched page states the claim, not that a second
// source does, and an answer resting on one author's pages read like any
// other. It is information only: one authoritative source can establish a
// claim alone, and no verdict, approval or confidence reads this.
type SourceClusters struct {
	Claims []ClusterCount `json:"claims"`
	// Units are the approved recommendations (r1…) and conclusions (k1…).
	Units []ClusterCount `json:"units"`
}

// ClusterCount is the clusters one claim or unit rests on, in the order its
// sources name them. Count is 0 for a claim that cites no fetched page.
type ClusterCount struct {
	ID       string   `json:"id"`
	Count    int      `json:"count"`
	Clusters []string `json:"clusters"`
}

// sourceClusters counts every source a claim cites, whatever was read of it;
// a computed claim carries its inputs' sources (prepareFigures), and a unit
// rests on all its claims', and on the inputs of a computation it names
// itself. Nil for an analysis with no claims.
func sourceClusters(a *agent.Analysis) *SourceClusters {
	if a == nil || len(a.Claims) == 0 {
		return nil
	}
	out := &SourceClusters{Claims: []ClusterCount{}, Units: []ClusterCount{}}
	e := newEvaluator(a, func(*agent.Claim) string { return "" })
	for _, c := range a.Claims {
		out.Claims = append(out.Claims, clusterCount(c.ID, c.Sources))
	}
	for _, u := range approved(a) {
		var all []string
		for _, id := range u.r.Claims {
			all = append(all, e.leafSources(id, map[string]bool{})...)
		}
		out.Units = append(out.Units, clusterCount(u.id, all))
	}
	return out
}

func clusterCount(id string, sources []string) ClusterCount {
	keys := []string{}
	for _, s := range sources {
		if k := tools.SourceCluster(s); k != "" && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	return ClusterCount{ID: id, Count: len(keys), Clusters: keys}
}
