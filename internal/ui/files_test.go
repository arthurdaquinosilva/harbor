package ui

import (
	"archive/tar"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowseFiles(t *testing.T) {
	m := press(demoModel(140, 40), "1", "b").(Model)
	if d := m.detail.files.dir; d != "/app" { // its working directory
		t.Errorf("starts in %s", d)
	}
	m = press(m, "left").(Model)
	b := m.detail.files
	if b.dir != "/" || len(b.list) == 0 || !b.list[0].Mode.IsDir() {
		t.Fatalf("starts in %q with %+v", b.dir, b.list)
	}
	choose := func(m Model, name string) Model {
		t.Helper()
		for i, f := range m.detail.files.list {
			if f.Name == name {
				m.detail.files.cur.Move(i-m.detail.files.cur.Pos, len(m.detail.files.list), m.fileRows())
				return m
			}
		}
		t.Fatalf("no %s in %s", name, m.detail.files.dir)
		return m
	}
	m = press(choose(m, "app"), "enter").(Model)
	m = press(choose(m, "config"), "enter").(Model)
	// A link opens what it leads to.
	m = press(choose(m, "current.json"), "enter").(Model)
	if f := m.detail.files.file; f == nil || f.path != "/app/config/production.json" || !strings.Contains(m.View(), "cacheSeconds") {
		t.Errorf("the link opened %+v", f)
	}
	// esc closes the file, not the container; ← goes up, to where we were.
	m = press(m, "esc").(Model)
	if m.detail == nil || m.detail.files.file != nil || m.detail.files.dir != "/app/config" {
		t.Fatal("esc did not go back to the directory")
	}
	m = press(m, "left").(Model)
	if f := m.detail.files.selected(); m.detail.files.dir != "/app" || f == nil || f.Name != "config" {
		t.Errorf("up leads to %s, at %+v", m.detail.files.dir, f)
	}
	m = press(choose(m, "package-lock.json"), "enter").(Model)
	if f := m.detail.files.file; f == nil || !f.binary || !strings.Contains(m.View(), "not text") {
		t.Errorf("a binary file shows as %+v", f)
	}
	if m = press(m, "esc", "esc").(Model); m.detail != nil {
		t.Error("esc does not leave the files")
	}
}

func TestSaveFiles(t *testing.T) {
	m := press(demoModel(140, 40), "1", "b").(Model)
	id, dir := m.detail.id, t.TempDir()
	to := filepath.Join(dir, "hosts")
	if _, n, err := saveFile(m.ctx, m.src, id, "/etc/hosts", to); err != nil || n == 0 {
		t.Fatal(n, err)
	}
	if b, _ := os.ReadFile(to); !strings.Contains(string(b), "ip6-localhost") {
		t.Errorf("saved %q", b)
	}
	if fi, _ := os.Stat(to); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if _, _, err := saveFile(m.ctx, m.src, id, "/etc/os-release", to); !os.IsExist(err) {
		t.Errorf("wrote over a file: %v", err)
	}
	arch := filepath.Join(dir, "etc.tar")
	if _, _, err := saveFile(m.ctx, m.src, id, "/etc", arch); err != nil {
		t.Fatal(err)
	}
	f, _ := os.Open(arch)
	defer f.Close()
	n := 0
	for tr := tar.NewReader(f); ; n++ {
		if _, err := tr.Next(); err != nil {
			if err != io.EOF {
				t.Error(err)
			}
			break
		}
	}
	if n < 5 {
		t.Errorf("the archive has %d entries", n)
	}
	// A copy that fails leaves nothing behind.
	broken := filepath.Join(dir, "broken")
	if _, _, err := saveNew(broken, io.MultiReader(strings.NewReader("half"), cutShort{})); err == nil {
		t.Error("a cut copy is taken for a whole one")
	}
	if _, err := os.Stat(broken); !os.IsNotExist(err) {
		t.Error("half a file is left")
	}
}

type cutShort struct{}

func (cutShort) Read([]byte) (int, error) { return 0, errors.New("the connection ended") }

func TestIsBinary(t *testing.T) {
	for in, want := range map[string]bool{"": false, "text\n": false, "é": false, "caf\xc3": false, "a\x00b": true, "\xff\xfe\xfd\xfc\xfb": true} {
		if isBinary([]byte(in)) != want {
			t.Errorf("%q: %v", in, !want)
		}
	}
}
