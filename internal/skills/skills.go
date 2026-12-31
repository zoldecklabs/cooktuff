// Package skills holds the skills that cooktuff ships and writes them into
// a project. They are not the skills in .agents/skills of this repository,
// which are for working on cooktuff itself.
package skills

import (
	"embed"
	"fmt"
	"path"
	"slices"

	"github.com/zoldecklabs/cooktuff/internal/config"
	"github.com/zoldecklabs/cooktuff/internal/generate"
)

// Each folder in builtin is one skill. Its SKILL.md is written as it is.
//
//go:embed builtin
var builtin embed.FS

const (
	// sharedSkills is the folder that every harness reads skills from,
	// itself or through a link.
	sharedSkills = ".agents/skills"
	// prefix keeps the built-in skills apart from the user's own.
	prefix    = "cooktuff-"
	skillFile = "SKILL.md"
)

// Skill is one skill that cooktuff ships.
type Skill struct {
	// Name is the name in the frontmatter and of the folder in the project:
	// "cooktuff-" and the folder in builtin.
	Name string
	// Content is the SKILL.md file.
	Content []byte
}

// Path returns where the skill is written, relative to the project root and
// with forward slashes.
func (s Skill) Path() string {
	return path.Join(sharedSkills, s.Name, skillFile)
}

// Builtin returns the skills that cooktuff ships, ordered by name.
func Builtin() ([]Skill, error) {
	folders, err := builtin.ReadDir("builtin")
	if err != nil {
		return nil, fmt.Errorf("list built-in skills: %w", err)
	}
	var all []Skill
	for _, folder := range folders {
		content, err := builtin.ReadFile(path.Join("builtin", folder.Name(), skillFile))
		if err != nil {
			return nil, fmt.Errorf("read built-in skill %s: %w", folder.Name(), err)
		}
		all = append(all, Skill{Name: prefix + folder.Name(), Content: content})
	}
	return all, nil
}

// Adapter writes the built-in skills. It belongs to no harness: register it
// with generate.RegisterAlways.
type Adapter struct{}

// Name returns the name of the adapter, which is not a harness id.
func (Adapter) Name() string { return "skills" }

// Outputs returns one file per built-in skill, or nothing when the config
// turns them off, so that sync removes the ones it wrote.
func (Adapter) Outputs(cfg config.Config, _ string) ([]generate.Output, error) {
	if !cfg.Skills.Builtin {
		return nil, nil
	}
	all, err := Builtin()
	if err != nil {
		return nil, err
	}
	outputs := make([]generate.Output, 0, len(all))
	for _, skill := range all {
		outputs = append(outputs, generate.File(skill.Path(), skill.Content, 0o644))
	}
	return outputs, nil
}

// Claims reports whether item is the file of a skill that this cooktuff
// ships. A skill that a later version drops must stay claimed here, or sync
// never removes it from the projects that have it.
func (Adapter) Claims(item generate.Item) bool {
	return item.Kind == generate.KindFile && generates(item.Path)
}

// Advice says what the user may do when the file of a built-in skill is not
// as cooktuff wrote it.
func (Adapter) Advice(p string) string {
	if !generates(p) {
		return ""
	}
	return "keep your copy in a folder with another name, or set builtin = false under [skills]"
}

func generates(p string) bool {
	// The folder is part of the binary, so it can be read.
	all, _ := Builtin()
	return slices.ContainsFunc(all, func(skill Skill) bool { return skill.Path() == p })
}
