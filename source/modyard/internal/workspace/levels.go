package workspace

import (
	"fmt"
	"strings"
)

// Levels groups the modules for release ordering. Level 0 holds the modules
// with no workspace dependencies; level n holds those whose workspace
// dependencies all sit in levels below n. Within a level modules are ordered
// by directory.
//
// A dependency cycle makes the ordering impossible and is an error naming the
// modules on the cycle.
func (w *Workspace) Levels() ([][]*Module, error) {
	placed := map[*Module]bool{}
	remaining := sortedByDir(w.Modules)
	var levels [][]*Module
	for len(remaining) > 0 {
		var level, rest []*Module
		for _, m := range remaining {
			if w.allPlaced(m, placed) {
				level = append(level, m)
			} else {
				rest = append(rest, m)
			}
		}
		if len(level) == 0 {
			return nil, w.cycleError(rest)
		}
		for _, m := range level {
			placed[m] = true
		}
		levels = append(levels, level)
		remaining = rest
	}
	return levels, nil
}

func (w *Workspace) allPlaced(m *Module, placed map[*Module]bool) bool {
	for _, d := range w.dependency[m] {
		if !placed[d] {
			return false
		}
	}
	return true
}

// cycleError reports one cycle among stuck, the modules no level could take.
// Each stuck module has a stuck dependency, since a module whose dependencies
// were all placed would have been placed too, so following first stuck
// dependencies from any stuck module must revisit one.
func (w *Workspace) cycleError(stuck []*Module) error {
	isStuck := map[*Module]bool{}
	for _, m := range stuck {
		isStuck[m] = true
	}
	var walk []*Module
	at := map[*Module]int{}
	cur := stuck[0]
	for {
		if i, seen := at[cur]; seen {
			return cycleErr(walk[i:])
		}
		at[cur] = len(walk)
		walk = append(walk, cur)
		for _, d := range w.dependency[cur] {
			if isStuck[d] {
				cur = d
				break
			}
		}
	}
}

func cycleErr(cycle []*Module) error {
	names := make([]string, 0, len(cycle)+1)
	for _, m := range cycle {
		names = append(names, m.Dir)
	}
	names = append(names, cycle[0].Dir)
	return fmt.Errorf("dependency cycle: %s", strings.Join(names, " -> "))
}
