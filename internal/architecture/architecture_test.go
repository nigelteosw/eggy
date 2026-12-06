package architecture

import (
	"bufio"
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const module = "github.com/nigelteosw/eggy/"

// A rule names packages and what nothing they depend on, directly or
// through another package, may be.
type rule struct {
	name string
	// from is a package prefix, relative to the module.
	from string
	// allowed, when set, is the only module packages it may depend on
	// besides the standard library. Anything else -- an adapter, YAML, a
	// provider SDK -- breaks the rule, including ones nobody has thought of.
	allowed []string
	// forbidden is module package prefixes it may never depend on.
	forbidden []string
}

var rules = []rule{
	{
		name:    "core stays provider-neutral",
		from:    "internal/core",
		allowed: []string{"internal/core", "internal/ports", "internal/themes"},
	},
	{
		name:    "ports stays provider-neutral",
		from:    "internal/ports",
		allowed: []string{"internal/ports", "internal/core", "internal/themes"},
	},
	{
		name:      "config sits below panel and bootstrap",
		from:      "internal/config",
		forbidden: []string{"internal/panel", "internal/bootstrap"},
	},
	{
		name:      "panel sits below bootstrap",
		from:      "internal/panel",
		forbidden: []string{"internal/bootstrap"},
	},
}

// graph is each module package's full set of dependencies, standard library
// left out, paths relative to the module where they are in it.
type graph map[string][]string

func TestBoundariesHold(t *testing.T) {
	g, err := load()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if !slices.ContainsFunc(keys(g), func(pkg string) bool { return under(pkg, r.from) }) {
			t.Errorf("%s: no package under %s; the rule checks nothing", r.name, r.from)
		}
	}
	for _, violation := range check(g, rules) {
		t.Error(violation)
	}
}

// The check itself must catch a crossing, or a broken loader or rule would
// pass every build.
func TestCheckReportsEachKindOfCrossing(t *testing.T) {
	g := graph{
		"internal/core/agent":      {"internal/ports", "internal/channel/telegram"},
		"internal/ports":           {"gopkg.in/yaml.v3"},
		"internal/config":          {"internal/panel"},
		"internal/panel/webui":     {"internal/bootstrap"},
		"internal/core/turns":      {"internal/ports", "internal/themes"},
		"internal/channel/discord": {"internal/bootstrap"},
	}
	got := check(g, rules)
	want := []string{"internal/core/agent", "internal/ports", "internal/config", "internal/panel/webui"}
	if len(got) != len(want) {
		t.Fatalf("violations = %q, want one each for %q", got, want)
	}
	for i, pkg := range want {
		if !strings.Contains(got[i], pkg+" depends on") {
			t.Errorf("violation %d = %q, want it to name %s", i, got[i], pkg)
		}
	}
}

func check(g graph, rules []rule) []string {
	var violations []string
	for _, r := range rules {
		for _, pkg := range keys(g) {
			if !under(pkg, r.from) {
				continue
			}
			for _, dep := range g[pkg] {
				if r.allowed != nil && !slices.ContainsFunc(r.allowed, func(prefix string) bool { return under(dep, prefix) }) ||
					slices.ContainsFunc(r.forbidden, func(prefix string) bool { return under(dep, prefix) }) {
					violations = append(violations, fmt.Sprintf("%s: %s depends on %s", r.name, pkg, dep))
				}
			}
		}
	}
	return violations
}

// load asks the go tool for every package's dependencies, so the graph is
// what the build sees, test-only imports left out.
func load() (graph, error) {
	root, err := exec.Command("go", "env", "GOMOD").Output()
	if err != nil {
		return nil, fmt.Errorf("go env GOMOD: %w", err)
	}
	cmd := exec.Command("go", "list", "-f", `{{.ImportPath}}{{range .Deps}} {{.}}{{end}}`, "./...")
	cmd.Dir = filepath.Dir(strings.TrimSpace(string(root)))
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	std, err := standard(cmd.Dir)
	if err != nil {
		return nil, err
	}
	g := graph{}
	lines := bufio.NewScanner(bytes.NewReader(out))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) == 0 {
			continue
		}
		pkg := strings.TrimPrefix(fields[0], module)
		deps := []string{}
		for _, dep := range fields[1:] {
			if !std[dep] {
				deps = append(deps, strings.TrimPrefix(dep, module))
			}
		}
		g[pkg] = deps
	}
	return g, lines.Err()
}

func standard(dir string) (map[string]bool, error) {
	cmd := exec.Command("go", "list", "std")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list std: %w", err)
	}
	std := map[string]bool{}
	for _, pkg := range strings.Fields(string(out)) {
		std[pkg] = true
	}
	return std, nil
}

func under(pkg, prefix string) bool {
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
}

func keys(g graph) []string {
	names := make([]string, 0, len(g))
	for name := range g {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
