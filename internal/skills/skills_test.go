package skills

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFind(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	user := filepath.Join(home, ".kdeps", "skills")
	project := filepath.Join(dir, ".kdeps", "skills")
	write(t, filepath.Join(user, "review", "SKILL.md"), "---\nname: Review\ndescription: How to\n  review code.\n---\n\nCheck errors first.\n")
	write(t, filepath.Join(user, "plain", "SKILL.md"), "No top here.\n")
	write(t, filepath.Join(user, "secret", "SKILL.md"), "---\nhidden: true\n---\nNot offered.\n")
	write(t, filepath.Join(user, "README.md"), "# About this folder\n")
	write(t, filepath.Join(project, "deploy.md"), "---\ndescription: How to deploy.\n---\r\nRun the tests.\r\n")
	write(t, filepath.Join(project, "review", "SKILL.md"), "---\nname: review\ndescription: The second one loses.\n---\nx\n")
	write(t, filepath.Join(dir, "extra", "one", "SKILL.md"), "---\ndescription: One skill folder.\n---\nBody.\n")
	write(t, filepath.Join(dir, "single.md"), "Just a file.\n")

	dirs := Dirs(home, dir, []string{"extra/one", "single.md", "missing"})
	list := Find(dirs)
	var names []string
	for _, skill := range list {
		names = append(names, skill.Name)
	}
	if want := []string{"deploy", "one", "plain", "review", "single"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("names %q, want %q", names, want)
	}
	byName := map[string]Skill{}
	for _, skill := range list {
		byName[skill.Name] = skill
	}
	if s := byName["review"]; s.Description != "How to review code." || s.Body != "Check errors first." || s.Root != user {
		t.Errorf("review: %+v", s)
	}
	if s := byName["deploy"]; s.Description != "How to deploy." || s.Body != "Run the tests." || s.Root != project {
		t.Errorf("deploy: %+v", s)
	}
	if s := byName["one"]; s.Root != filepath.Join(dir, "extra", "one") {
		t.Errorf("one: %+v", s)
	}

	roots := Roots(list)
	if len(roots) != 4 {
		t.Errorf("roots %q", roots)
	}
	if got := Find([]string{filepath.Join(home, "nothing")}); len(got) != 0 {
		t.Errorf("found %v in a missing folder", got)
	}
}
