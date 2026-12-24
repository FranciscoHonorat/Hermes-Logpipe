package archtest_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type prodFile struct {
	relPath string
	fset    *token.FileSet
	astFile *ast.File
	imports map[string]string // local identifier -> import path
}

type prodPackage struct {
	relPath string // e.g. "internal/event", "cmd/logpipe"
	imports map[string]struct{}
	files   []prodFile
}

type workspaceSnapshot struct {
	root         string
	modulePrefix string
	goMod        string
	pkgs         map[string]*prodPackage
}

var (
	workspaceOnce sync.Once
	workspaceData workspaceSnapshot
	workspaceErr  error
)

func loadWorkspace(t *testing.T) workspaceSnapshot {
	t.Helper()
	workspaceOnce.Do(func() {
		workspaceData, workspaceErr = scanWorkspace()
	})
	require.NoError(t, workspaceErr)
	require.NotEmpty(t, workspaceData.pkgs, "expected at least one production package")
	return workspaceData
}

func scanWorkspace() (workspaceSnapshot, error) {
	root, err := findRepoRoot()
	if err != nil {
		return workspaceSnapshot{}, err
	}

	// #nosec G304 -- path is resolved directly from the repository root containing go.mod.
	goModBytes, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return workspaceSnapshot{}, fmt.Errorf("read go.mod: %w", err)
	}
	goMod := string(goModBytes)
	modPath, err := parseModulePath(goMod)
	if err != nil {
		return workspaceSnapshot{}, err
	}

	pkgs := make(map[string]*prodPackage)
	for _, topDir := range []string{"cmd", "internal"} {
		base := filepath.Join(root, topDir)
		walkErr := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			return addProdFile(root, path, pkgs)
		})
		if walkErr != nil {
			return workspaceSnapshot{}, walkErr
		}
	}

	return workspaceSnapshot{
		root:         root,
		modulePrefix: modPath + "/",
		goMod:        goMod,
		pkgs:         pkgs,
	}, nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not locate go.mod from working directory")
		}
		dir = parent
	}
}

func parseModulePath(goMod string) (string, error) {
	for _, line := range strings.Split(goMod, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}
	return "", fmt.Errorf("module directive not found in go.mod")
}

func addProdFile(root, path string, pkgs map[string]*prodPackage) error {
	relFile, err := filepath.Rel(root, path)
	if err != nil {
		return err
	}
	relPkg := filepath.ToSlash(filepath.Dir(relFile))

	fset := token.NewFileSet()
	astFile, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
	if err != nil {
		return err
	}

	pkg, ok := pkgs[relPkg]
	if !ok {
		pkg = &prodPackage{
			relPath: relPkg,
			imports: make(map[string]struct{}),
		}
		pkgs[relPkg] = pkg
	}

	fileImports := make(map[string]string, len(astFile.Imports))
	for _, spec := range astFile.Imports {
		impPath, unquoteErr := strconv.Unquote(spec.Path.Value)
		if unquoteErr != nil {
			return unquoteErr
		}
		pkg.imports[impPath] = struct{}{}

		localName := defaultImportName(impPath)
		if spec.Name != nil {
			localName = spec.Name.Name
		}
		fileImports[localName] = impPath
	}

	pkg.files = append(pkg.files, prodFile{
		relPath: filepath.ToSlash(relFile),
		fset:    fset,
		astFile: astFile,
		imports: fileImports,
	})
	return nil
}

func defaultImportName(impPath string) string {
	if idx := strings.LastIndex(impPath, "/"); idx >= 0 {
		return impPath[idx+1:]
	}
	return impPath
}

func sortedKeys(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func readRepoFile(t *testing.T, root string, elem ...string) string {
	t.Helper()
	parts := append([]string{root}, elem...)
	// #nosec G304 -- helper only reads static repository-relative files during tests.
	data, err := os.ReadFile(filepath.Join(parts...))
	require.NoError(t, err)
	return string(data)
}

func inspectSelectors(pkg *prodPackage, fn func(pf prodFile, impPath, selName string, pos token.Position)) {
	for _, pf := range pkg.files {
		ast.Inspect(pf.astFile, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			impPath, imported := pf.imports[ident.Name]
			if !imported {
				return true
			}
			fn(pf, impPath, sel.Sel.Name, pf.fset.Position(sel.Pos()))
			return true
		})
	}
}

func stripYAMLComments(raw string) string {
	var b strings.Builder
	for _, line := range strings.Split(raw, "\n") {
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		b.WriteString(strings.TrimSpace(line))
		b.WriteByte('\n')
	}
	return b.String()
}

func TestArchitectureDependencyBoundaries(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)

	// Allowed internal dependencies per package (ADRs 0002, 0005, 0007).
	// Any new production package must be registered deliberately so
	// dependency direction stays explicit and acyclic.
	allowedInternal := map[string][]string{
		"internal/event":    {},
		"internal/logio":    {}, // ADR 0005: logio must not depend on internal/event
		"internal/apt":      {"internal/event", "internal/logio"},
		"internal/dpkg":     {"internal/event", "internal/logio"},
		"internal/journald": {"internal/event", "internal/logio"},
		"internal/fanin":    {"internal/event"}, // must not couple to concrete producers
		"internal/hermes":   {"internal/logio"},
		"internal/report":   {"internal/event", "internal/hermes"},
		"internal/resumo": {
			"internal/apt",
			"internal/dpkg",
			"internal/event",
			"internal/fanin",
			"internal/hermes",
			"internal/journald",
			"internal/logio",
			"internal/report",
		},
		"cmd/logpipe": {"internal/apt", "internal/dpkg", "internal/resumo"},
	}

	for pkgPath, pkg := range ws.pkgs {
		allowed, known := allowedInternal[pkgPath]
		require.Truef(t, known, "unregistered production package %q: update architecture boundary table in arch_test.go", pkgPath)

		for _, imp := range sortedKeys(pkg.imports) {
			if !strings.HasPrefix(imp, ws.modulePrefix) {
				continue
			}
			relImp := strings.TrimPrefix(imp, ws.modulePrefix)
			assert.Containsf(t, allowed, relImp, "architecture violation: %q must not import %q (allowed: %v)", pkgPath, relImp, allowed)
		}
	}

	// Pure domain contract: internal/event must never touch filesystem or processes.
	eventPkg := ws.pkgs["internal/event"]
	require.NotNil(t, eventPkg)
	for _, forbidden := range []string{"os", "os/exec", "path/filepath", "syscall"} {
		_, found := eventPkg.imports[forbidden]
		assert.Falsef(t, found, "internal/event must remain pure and not import %q", forbidden)
	}
}

func TestArchitectureNoNetworkOrServerImports(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)

	// Logpipe is a 100% offline local adapter through Phase 5 (no open ports, no outbound network).
	forbiddenPrefixes := []string{"net", "crypto/tls"}

	for pkgPath, pkg := range ws.pkgs {
		for _, imp := range sortedKeys(pkg.imports) {
			for _, prefix := range forbiddenPrefixes {
				if imp == prefix || strings.HasPrefix(imp, prefix+"/") {
					t.Errorf("architecture violation: %q imports forbidden network package %q", pkgPath, imp)
				}
			}
		}
	}
}

func TestArchitectureNoDirectHermesPipeDependency(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)

	// ADR 0002: composition with hermes-pipe must happen strictly via JSONL subprocess.
	assert.NotContains(t, ws.goMod, "hermes-pipe", "go.mod must not depend on hermes-pipe as a Go module (ADR 0002)")

	for pkgPath, pkg := range ws.pkgs {
		for _, imp := range sortedKeys(pkg.imports) {
			assert.NotContainsf(t, imp, "hermes-pipe", "package %q must not import hermes-pipe directly (ADR 0002)", pkgPath)
		}
	}
}

func TestArchitectureZeroThirdPartyRuntimeDeps(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)

	for pkgPath, pkg := range ws.pkgs {
		for _, imp := range sortedKeys(pkg.imports) {
			if strings.HasPrefix(imp, ws.modulePrefix) {
				continue
			}
			// Go stdlib import paths never contain a domain dot in the first path segment.
			firstSegment, _, _ := strings.Cut(imp, "/")
			assert.Falsef(t, strings.Contains(firstSegment, "."),
				"production package %q imports external dependency %q; keep production binary stdlib-only unless justified by ADR",
				pkgPath, imp)
		}
	}
}

func TestArchitectureSubprocessIsolation(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)

	allowedExec := []string{"internal/journald", "internal/hermes"}

	for pkgPath, pkg := range ws.pkgs {
		if _, usesExec := pkg.imports["os/exec"]; usesExec {
			assert.Containsf(t, allowedExec, pkgPath,
				"architecture violation: %q imports os/exec; only %v may spawn subprocesses", pkgPath, allowedExec)
		}
	}
}

func TestArchitectureNoBufioScannerInProduction(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)

	// ADR 0005: bufio.Scanner imposes a 64 KiB token cap that breaks on real apt/journald lines.
	for _, pkg := range ws.pkgs {
		inspectSelectors(pkg, func(pf prodFile, impPath, selName string, pos token.Position) {
			if impPath == "bufio" && (selName == "Scanner" || selName == "NewScanner") {
				t.Errorf("%s:%d uses bufio.%s; use logio.ScanLines or bufio.Reader instead (ADR 0005)",
					pf.relPath, pos.Line, selName)
			}
		})
	}
}

func TestArchitectureHTMLTemplateOnly(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)

	// ADR 0007: HTML reports must use html/template for automatic XSS escaping, never text/template.
	for pkgPath, pkg := range ws.pkgs {
		_, usesTextTemplate := pkg.imports["text/template"]
		assert.Falsef(t, usesTextTemplate, "package %q must not import text/template; use html/template for safe rendering", pkgPath)
	}

	reportPkg := ws.pkgs["internal/report"]
	require.NotNil(t, reportPkg)
	_, usesHTMLTemplate := reportPkg.imports["html/template"]
	assert.True(t, usesHTMLTemplate, "internal/report must use html/template for HTML report rendering")
}

func TestArchitectureLibraryPurity(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)

	deterministicPackages := map[string]bool{
		"internal/event":    true,
		"internal/logio":    true,
		"internal/apt":      true,
		"internal/dpkg":     true,
		"internal/journald": true,
		"internal/fanin":    true,
		"internal/hermes":   true,
		"internal/report":   true,
	}

	for pkgPath, pkg := range ws.pkgs {
		if !strings.HasPrefix(pkgPath, "internal/") {
			continue
		}

		inspectSelectors(pkg, func(pf prodFile, impPath, selName string, pos token.Position) {
			// Internal packages must not write directly to stdout/stderr or terminate via std log.
			if impPath == "fmt" && strings.HasPrefix(selName, "Print") {
				t.Errorf("%s:%d references fmt.%s inside internal package; write to an io.Writer or return values instead",
					pf.relPath, pos.Line, selName)
			}
			if impPath == "log" && (strings.HasPrefix(selName, "Print") ||
				strings.HasPrefix(selName, "Fatal") ||
				strings.HasPrefix(selName, "Panic")) {
				t.Errorf("%s:%d references log.%s inside internal package; return errors instead",
					pf.relPath, pos.Line, selName)
			}

			// Core packages must stay deterministic (catches both time.Now() calls and time.Now function values).
			if deterministicPackages[pkgPath] && impPath == "time" && selName == "Now" {
				t.Errorf("%s:%d references time.Now inside deterministic package %q; inject time as a parameter",
					pf.relPath, pos.Line, pkgPath)
			}
		})
	}
}

func TestArchitectureDocsAndConfigConsistency(t *testing.T) {
	t.Parallel()
	ws := loadWorkspace(t)

	// Every ADR file must be linked from README.md to avoid documentation drift.
	readme := readRepoFile(t, ws.root, "README.md")
	adrMatches, err := filepath.Glob(filepath.Join(ws.root, "docs", "adr", "*.md"))
	require.NoError(t, err)
	require.NotEmpty(t, adrMatches, "expected ADR markdown files in docs/adr/")

	for _, adrPath := range adrMatches {
		relADR, relErr := filepath.Rel(ws.root, adrPath)
		require.NoError(t, relErr)
		relADR = filepath.ToSlash(relADR)
		assert.Containsf(t, readme, relADR, "README.md must link ADR %q", relADR)
	}

	// Reference resumo pipeline config must declare version 1, stages in pipeline order, and zero URLs.
	rawCfg := readRepoFile(t, ws.root, "configs", "resumo.yaml")
	activeCfg := stripYAMLComments(rawCfg)

	assert.Contains(t, activeCfg, "version: 1", "configs/resumo.yaml must declare schema version: 1")

	requiredStages := []string{"type: triage", "type: filter", "type: dedup", "type: aggregate"}
	lastPos := -1
	for _, stage := range requiredStages {
		idx := strings.Index(activeCfg, stage)
		require.NotEqualf(t, -1, idx, "configs/resumo.yaml must declare active stage %q", stage)
		assert.Greaterf(t, idx, lastPos, "stage %q must appear in order %v", stage, requiredStages)
		lastPos = idx
	}

	assert.NotContains(t, activeCfg, "http://", "configs/resumo.yaml must stay strictly offline")
	assert.NotContains(t, activeCfg, "https://", "configs/resumo.yaml must stay strictly offline")
}
