// Package agent embeds the guides and the agent skill.
package agent

import (
	"embed"
	"sort"
	"strings"
)

//go:embed guides/*.md
var guides embed.FS

//go:embed skill.md
var skill string

// Topics lists the guide topics.
func Topics() []string {
	ents, _ := guides.ReadDir("guides")
	var out []string
	for _, e := range ents {
		out = append(out, strings.TrimSuffix(e.Name(), ".md"))
	}
	sort.Strings(out)
	return out
}

// Guide returns the guide for topic.
func Guide(topic string) (string, bool) {
	b, err := guides.ReadFile("guides/" + topic + ".md")
	return string(b), err == nil
}

// Marker identifies files managed by git-workspace.
const Marker = "<!-- managed by git-workspace"

// Skill returns SKILL.md stamped with version.
func Skill(version string) string { return strings.ReplaceAll(skill, "{{VERSION}}", version) }
