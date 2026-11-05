package main

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestRender(t *testing.T) {
	docs := fstest.MapFS{
		"resources/host.md":   {Data: []byte("---\npage_title: \"ansible_host Resource - ansible\"\nsubcategory: \"\"\ndescription: |-\n  An inventory host. Second sentence.\n  More.\n---\n\n# ansible_host\n")},
		"data-sources/run.md": {Data: []byte("---\ndescription: \"Reads a past run\"\n---\n")},
	}
	out, err := render(docs, "docs", ".claude/skills/ansible-provider")
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		"name: ansible-provider",
		"- [`ansible_host`](../../../docs/resources/host.md): An inventory host.\n",
		"- [`ansible_run`](../../../docs/data-sources/run.md): Reads a past run\n",
		"## Actions (Terraform only)\n\nNone yet.",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
}

func TestRenderEmpty(t *testing.T) {
	out, err := render(fstest.MapFS{}, "docs", ".claude/skills/ansible-provider")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "No types are registered yet") {
		t.Errorf("empty docs: %s", out)
	}
}
