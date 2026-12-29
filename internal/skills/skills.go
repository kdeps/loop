// Package skills finds the skills of the user: markdown files that tell the
// agent how to do one kind of work. kdeps gives the names to the model, and
// the model reads one in full when a request needs it.
package skills

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Skill is one skill.
type Skill struct {
	Name        string
	Description string
	// File is the markdown file of the skill.
	File string
	// Body is the text of the skill, without the lines at its top.
	Body string
	// Root is the folder or file that loop gives to kdeps for this skill.
	Root string
}

// Dirs are the places where loop looks for skills, in order: the folders of
// kdeps for the user, the folder of the project, then extra, the paths of
// the settings. A relative path in extra is relative to dir.
func Dirs(userHome, dir string, extra []string) []string {
	var dirs []string
	if userHome != "" {
		dirs = append(dirs,
			filepath.Join(userHome, ".kdeps", "skills"),
			filepath.Join(userHome, ".agents", "skills"))
	}
	if dir != "" {
		dirs = append(dirs, filepath.Join(dir, ".kdeps", "skills"))
	}
	for _, path := range extra {
		if strings.HasPrefix(path, "~/") && userHome != "" {
			path = filepath.Join(userHome, path[2:])
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		dirs = append(dirs, path)
	}
	return dirs
}

// Find gives the skills in paths, by name. The first skill with a name wins.
// A path is a folder with a SKILL.md, a folder of such folders, a folder
// with markdown files that have a name or a description at the top, or one
// such file. A path that is not there has no skills.
func Find(paths []string) []Skill {
	var list []Skill
	seen := map[string]bool{}
	add := func(file, root string, strict bool) {
		skill, ok := read(file, strict)
		if !ok || seen[skill.Name] {
			return
		}
		seen[skill.Name] = true
		skill.Root = root
		list = append(list, skill)
	}
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		if !info.IsDir() {
			add(path, path, false)
			continue
		}
		if own := filepath.Join(path, "SKILL.md"); exists(own) {
			add(own, path, false)
			continue
		}
		entries, err := os.ReadDir(path)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			full := filepath.Join(path, entry.Name())
			switch {
			case isDir(full):
				if file := filepath.Join(full, "SKILL.md"); exists(file) {
					add(file, path, false)
				}
			case strings.EqualFold(filepath.Ext(entry.Name()), ".md"):
				// A README.md in the folder is not a skill.
				add(full, path, true)
			}
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

// Roots are the paths that hold the skills of list, each one time, in the
// order of the first skill of each.
func Roots(list []Skill) []string {
	var roots []string
	seen := map[string]bool{}
	for _, skill := range list {
		if !seen[skill.Root] {
			seen[skill.Root] = true
			roots = append(roots, skill.Root)
		}
	}
	sort.Strings(roots)
	return roots
}

// read reads one skill file. strict wants a name or a description at the top.
func read(file string, strict bool) (Skill, bool) {
	data, err := os.ReadFile(file)
	if err != nil {
		return Skill{}, false
	}
	var front struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
		Hidden      bool   `yaml:"hidden"`
	}
	body := strings.ReplaceAll(string(data), "\r\n", "\n")
	if rest, ok := strings.CutPrefix(body, "---\n"); ok {
		if top, after, found := strings.Cut(rest, "\n---"); found {
			// A top that is not YAML leaves the name to the file.
			_ = yaml.Unmarshal([]byte(top), &front)
			body = strings.TrimPrefix(after, "\n")
		}
	}
	if front.Hidden || (strict && front.Name == "" && front.Description == "") {
		return Skill{}, false
	}
	name := strings.TrimSpace(front.Name)
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
		if strings.EqualFold(filepath.Base(file), "SKILL.md") {
			name = filepath.Base(filepath.Dir(file))
		}
	}
	name = strings.ToLower(strings.Join(strings.Fields(name), "-"))
	if name == "" {
		return Skill{}, false
	}
	return Skill{
		Name:        name,
		Description: strings.Join(strings.Fields(front.Description), " "),
		File:        file,
		Body:        strings.TrimSpace(body),
	}, true
}

func exists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
