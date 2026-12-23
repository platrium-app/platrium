package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"platrium/internal/infra/db"
	"platrium/internal/infra/kvstore"
)

// part is something the engine keeps its data in, which comes in several kinds.
// Drivers state facts about themselves, and the rules below only use those, so a
// new driver needs no new rule.
type part struct {
	setting string
	chosen  string
	// kinds has every value the setting may have, and whether several processes
	// can use that kind at once.
	kinds map[string]bool
	// required says that a missing value has been reported already.
	required bool
}

func parts(c Config) []part {
	return []part{
		{setting: "DB_DRIVER", chosen: c.DB.DriverName(), kinds: db.Drivers(), required: true},
		{setting: "KV_BACKEND", chosen: c.KV.Driver(), kinds: kvstore.Drivers()},
	}
}

// checkDeployment returns why these parts don't work with the deployment type.
func (c Config) checkDeployment(parts []part) []string {
	if c.Deployment != Standalone && c.Deployment != Cluster {
		return []string{fmt.Sprintf("PLATRIUM_DEPLOYMENT_TYPE=%s isn't known. Use standalone or cluster.", c.Deployment)}
	}
	cluster := c.Deployment == Cluster

	var problems []string
	for _, p := range parts {
		var usable []string
		for _, kind := range slices.Sorted(maps.Keys(p.kinds)) {
			if p.kinds[kind] || !cluster {
				usable = append(usable, kind)
			}
		}
		advice := fmt.Sprintf("Use %s.", orList(usable))
		if len(usable) == 0 {
			advice = fmt.Sprintf("This version has no %s that can, so use PLATRIUM_DEPLOYMENT_TYPE=standalone.", p.setting)
		}

		shareable, known := p.kinds[p.chosen]
		switch {
		case p.chosen == "" && p.required:
		case p.chosen == "" && cluster:
			problems = append(problems, fmt.Sprintf("%s is not set, and a cluster needs one that several processes can share. %s", p.setting, advice))
		case p.chosen == "":
			problems = append(problems, fmt.Sprintf("%s is not set. %s", p.setting, advice))
		case !known:
			problems = append(problems, fmt.Sprintf("%s=%s isn't known. %s", p.setting, p.chosen, advice))
		case cluster && !shareable:
			problems = append(problems, fmt.Sprintf("%s=%s can't be shared between processes, which a cluster needs. %s", p.setting, p.chosen, advice))
		}
	}
	return problems
}

func orList(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " or " + s[len(s)-1]
}
