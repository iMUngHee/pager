package policy

import (
	"testing"
	"testing/fstest"
)

// TestChecksCatchWhatTheyName runs each check on a small tree that breaks its
// rule and on the closest one that does not. A check that stops seeing its
// violation passes the real tree in silence; this is what notices.
func TestChecksCatchWhatTheyName(t *testing.T) {
	imp := func(pkg, path string) string { return "package " + pkg + "\n\nimport _ \"" + path + "\"\n" }
	for _, tc := range []struct {
		name  string
		check func([]file) []string
		bad   map[string]string
		good  map[string]string
	}{
		{"domain reaching up", checkLayers,
			map[string]string{"internal/registry/a.go": imp("registry", module+"internal/deliver")},
			map[string]string{"internal/deliver/a.go": imp("deliver", module+"internal/registry")}},
		{"domain waking a host", checkLayers,
			map[string]string{"internal/deliver/a.go": imp("deliver", module+"internal/wake")},
			map[string]string{"internal/dispatch/a.go": imp("dispatch", module+"internal/wake")}},
		{"a file for another system", checkLayers,
			map[string]string{"internal/wake/a_windows.go": imp("wake", module+"internal/store")},
			map[string]string{"internal/wake/a_windows.go": imp("wake", module+"internal/display")}},
		{"a package without a layer", checkLayers,
			map[string]string{"internal/util/a.go": "package util\n"},
			map[string]string{"internal/store/storetest/a.go": "package storetest\n"}},
		{"production importing a test package", checkLayers,
			map[string]string{"internal/registry/a.go": imp("registry", module+"internal/store/storetest")},
			map[string]string{"internal/registry/a_test.go": imp("registry", module+"internal/store/storetest")}},
		{"SQL at the edge", checkConfinedImports,
			map[string]string{"internal/mcpsrv/a.go": imp("mcpsrv", "database/sql")},
			map[string]string{"internal/peers/a.go": imp("peers", "database/sql")}},
		{"a network client outside the hosts", checkConfinedImports,
			map[string]string{"internal/relay/a.go": imp("relay", "net/http")},
			map[string]string{"internal/codex/a.go": imp("codex", "net/http")}},
		{"a statement without an import", checkStoreAccess,
			map[string]string{"internal/dispatch/a.go": "package dispatch\n\nfunc f(st S) { st.QueryRowContext(nil, \"\") }\n"},
			map[string]string{"internal/registry/a.go": "package registry\n\nfunc f(st S) { st.QueryRowContext(nil, \"\") }\n"}},
		{"the raw handle", checkStoreAccess,
			map[string]string{"internal/registry/a.go": "package registry\n\nfunc f(st S) { st.DB() }\n"},
			map[string]string{"internal/registry/a_test.go": "package registry\n\nfunc f(st S) { st.DB() }\n"}},
		{"a second insert", checkOneMessageInsert,
			map[string]string{"internal/relay/in.go": "package relay\n\nconst q = `INSERT INTO messages(alias) VALUES (?)`\n"},
			map[string]string{"internal/relay/in.go": "package relay\n\nconst q = `INSERT INTO peer_links(link_id) VALUES (?)`\n"}},
		{"the wall clock", checkWallClock,
			map[string]string{"internal/deliver/a.go": "package deliver\n\nimport \"time\"\n\nvar t = time.Now()\n"},
			map[string]string{"internal/deliver/a.go": "package deliver\n\nimport \"time\"\n\nvar t = time.UnixMilli(0)\n"}},
		{"the wall clock under another name", checkWallClock,
			map[string]string{"internal/deliver/a.go": "package deliver\n\nimport wall \"time\"\n\nvar t = wall.Now()\n"},
			map[string]string{"internal/deliver/a.go": "package deliver\n\nvar t = st.Now()\n"}},
		{"a second insert in the owner's file", checkOneMessageInsert,
			map[string]string{"internal/deliver/message.go": "package deliver\n\nconst a, b = `INSERT INTO messages(x)`, `INSERT INTO messages(y)`\n"},
			map[string]string{"internal/deliver/message.go": "package deliver\n\nconst a = `INSERT INTO messages(x)`\n"}},
		{"a TestMain that pins nothing", checkHostsPinned,
			map[string]string{
				"internal/hookio/a.go":      imp("hookio", module+"internal/wake"),
				"internal/hookio/a_test.go": "package hookio\n\nfunc TestMain(m *M) { m.Run() }\n",
			},
			map[string]string{
				"internal/hookio/a.go":      imp("hookio", module+"internal/wake"),
				"internal/hookio/a_test.go": "package hookio\n\nfunc TestMain(m *M) { os.Setenv(\"PAGER_WAKE\", \"off\"); m.Run() }\n",
			}},
		{"tests that could wake someone", checkHostsPinned,
			map[string]string{"internal/hookio/a.go": imp("hookio", module+"internal/dispatch")},
			map[string]string{
				"internal/hookio/a.go":      imp("hookio", module+"internal/dispatch"),
				"internal/hookio/a_test.go": "package hookio\n\nfunc TestMain(m *M) { os.Setenv(\"PAGER_WAKE\", \"off\") }\n",
			}},
		{"a planning file", checkNoWorkArtifacts,
			map[string]string{"internal/store/a.go": "package store\n\n// See .agents/plans/x.md.\n"},
			map[string]string{"internal/store/a.go": "package store\n\n// pager runs without .agents.\n"}},
		{"an untranslated document", checkDocsHaveKorean,
			map[string]string{"docs/new.md": "# New\n"},
			map[string]string{"docs/new.md": "# New\n", "docs/new.ko.md": "# New\n", "CHANGELOG.md": "# Changelog\n"}},
		{"a rule without a tag", checkRuleTags,
			map[string]string{"CONVENTIONS.md": "# C\n\n- Do this.\n"},
			map[string]string{"CONVENTIONS.md": "# C\n\n- Do this.\n  [unchecked: a reviewer weighs it]\n"}},
		{"a rule naming a missing check", checkRuleTags,
			map[string]string{"CONVENTIONS.md": "# C\n\n- Do this.\n  [check: TestGone, make vet]\n", "Makefile": "vet: ## x\n"},
			map[string]string{"CONVENTIONS.md": "# C\n\n- Do this.\n  [check: TestHere, make vet]\n", "Makefile": "vet: ## x\n",
				"internal/store/a_test.go": "package store\n\nfunc TestHere(t *T) {}\n"}},
		{"a rule excused in one word", checkRuleTags,
			map[string]string{"CONVENTIONS.md": "# C\n\n- Do this.\n  [unchecked: judgment]\n"},
			map[string]string{"CONVENTIONS.md": "# C\n\n- Do this.\n  [unchecked: judgment about real callers]\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.check(load(t, tree(tc.bad))); len(got) == 0 {
				t.Error("the violation passed")
			}
			if got := tc.check(load(t, tree(tc.good))); len(got) != 0 {
				t.Errorf("the legitimate change was refused: %q", got)
			}
		})
	}
}

func tree(files map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for name, src := range files {
		out[name] = &fstest.MapFile{Data: []byte(src)}
	}
	return out
}
