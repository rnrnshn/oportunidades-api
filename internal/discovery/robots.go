package discovery

import (
	"bufio"
	"regexp"
	"strings"
)

const botName = "oportunidadesbot"

// Robots holds the Allow/Disallow rules of the group that applies to our bot:
// a group naming OportunidadesBot if one exists, else the "*" group.
type Robots struct {
	allow    []string
	disallow []string
}

type robotsGroup struct {
	agents   []string
	allow    []string
	disallow []string
}

func ParseRobots(body string) Robots {
	var groups []*robotsGroup
	var current *robotsGroup
	lastWasAgent := false
	scanner := bufio.NewScanner(strings.NewReader(body))
	for scanner.Scan() {
		line, _, _ := strings.Cut(scanner.Text(), "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch key {
		case "user-agent":
			if current == nil || !lastWasAgent {
				current = &robotsGroup{}
				groups = append(groups, current)
			}
			current.agents = append(current.agents, strings.ToLower(value))
			lastWasAgent = true
		case "allow", "disallow":
			lastWasAgent = false
			if current == nil || value == "" {
				continue
			}
			if key == "allow" {
				current.allow = append(current.allow, value)
			} else {
				current.disallow = append(current.disallow, value)
			}
		default:
			lastWasAgent = false
		}
	}

	var wildcard *robotsGroup
	for _, group := range groups {
		for _, agent := range group.agents {
			if strings.Contains(agent, botName) {
				return Robots{allow: group.allow, disallow: group.disallow}
			}
			if agent == "*" && wildcard == nil {
				wildcard = group
			}
		}
	}
	if wildcard == nil {
		return Robots{}
	}
	return Robots{allow: wildcard.allow, disallow: wildcard.disallow}
}

// Allowed applies the longest matching rule; Allow wins a tie. Supports "*" and a trailing "$".
func (r Robots) Allowed(path string) bool {
	if path == "" {
		path = "/"
	}
	best, allowed := -1, true
	for _, rule := range r.disallow {
		if n := ruleMatch(rule, path); n > best {
			best, allowed = n, false
		}
	}
	for _, rule := range r.allow {
		if n := ruleMatch(rule, path); n >= best && n >= 0 {
			best, allowed = n, true
		}
	}
	return allowed
}

// ruleMatch returns the rule length when it matches, or -1.
func ruleMatch(rule, path string) int {
	pattern := "^" + strings.ReplaceAll(regexp.QuoteMeta(strings.TrimSuffix(rule, "$")), `\*`, ".*")
	if strings.HasSuffix(rule, "$") {
		pattern += "$"
	}
	matched, err := regexp.MatchString(pattern, path)
	if err != nil || !matched {
		return -1
	}
	return len(rule)
}
