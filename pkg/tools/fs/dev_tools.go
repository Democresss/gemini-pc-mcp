package fs

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	iofs "io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Waddah0-0/gemini-pc-mcp/pkg/tools"
)

var ignoredProjectDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"dist":         true,
	"build":        true,
	".next":        true,
	"vendor":       true,
	"__pycache__":  true,
	"target":       true,
	".venv":        true,
	"venv":         true,
	".idea":        true,
	".vscode":      true,
	"coverage":     true,
}

type projectMapInput struct {
	Path       string `json:"path" jsonschema:"Root project directory path"`
	MaxDepth   int    `json:"max_depth,omitempty" jsonschema:"Maximum recursion depth (default 4, max 8)"`
	MaxEntries int    `json:"max_entries,omitempty" jsonschema:"Maximum files/folders returned (default 200, max 600)"`
}

type projectMapOutput struct {
	Root      string   `json:"root"`
	Count     int      `json:"count"`
	Truncated bool     `json:"truncated,omitempty"`
	Tree      []string `json:"tree"`
}

func registerProjectMap(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "project_map",
		Title:       "Map Local Code Project Tree",
		Description: "Return a clean, compact directory tree of a local code project, automatically skipping noise folders (.git, node_modules, dist, build, .next, vendor, __pycache__, .venv).",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Map Local Code Project Tree",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(_ context.Context, in projectMapInput) (projectMapOutput, error) {
		root := strings.TrimSpace(in.Path)
		if root == "" {
			return projectMapOutput{}, errors.New("path is required")
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			return projectMapOutput{}, err
		}
		if err := deps.Policy.CheckPath(abs, false); err != nil {
			return projectMapOutput{}, err
		}
		maxDepth := in.MaxDepth
		if maxDepth <= 0 {
			maxDepth = 4
		}
		if maxDepth > 8 {
			maxDepth = 8
		}
		maxEntries := in.MaxEntries
		if maxEntries <= 0 {
			maxEntries = 200
		}
		if maxEntries > 600 {
			maxEntries = 600
		}

		var tree []string
		truncated := false
		_ = filepath.WalkDir(abs, func(p string, d iofs.DirEntry, err error) error {
			if err != nil || p == abs {
				return nil
			}
			rel, relErr := filepath.Rel(abs, p)
			if relErr != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() && ignoredProjectDirs[strings.ToLower(name)] {
				return filepath.SkipDir
			}
			depth := strings.Count(filepath.ToSlash(rel), "/") + 1
			if depth > maxDepth {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if len(tree) >= maxEntries {
				truncated = true
				return iofs.SkipAll
			}
			label := filepath.ToSlash(rel)
			if d.IsDir() {
				label += "/"
			}
			tree = append(tree, label)
			return nil
		})

		return projectMapOutput{
			Root:      abs,
			Count:     len(tree),
			Truncated: truncated,
			Tree:      tree,
		}, nil
	})
}

type codeOutlineInput struct {
	Path string `json:"path" jsonschema:"Path to a source code file (.go, .ts, .tsx, .js, .jsx, .py, .rs, .java, .cs, .ps1)"`
}

type outlineSymbol struct {
	Line      int    `json:"line"`
	Signature string `json:"signature"`
}

type codeOutlineOutput struct {
	Path       string          `json:"path"`
	TotalLines int             `json:"total_lines"`
	Symbols    []outlineSymbol `json:"symbols"`
}

var outlinePattern = regexp.MustCompile(`^\s*(export\s+)?(default\s+)?(async\s+)?(func|type|class|interface|struct|enum|def|function|const\s+\w+\s*=\s*(async\s*)?\(|fn\s+|pub\s+(fn|struct|enum|trait)|public\s+|private\s+|protected\s+)`)

func registerCodeOutline(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "code_outline",
		Title:       "Extract Code File Symbol Outline",
		Description: "Quickly list functions, types, classes, interfaces, and methods with line numbers from a local source file without reading the entire file.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Extract Code File Symbol Outline",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(_ context.Context, in codeOutlineInput) (codeOutlineOutput, error) {
		p := strings.TrimSpace(in.Path)
		if p == "" {
			return codeOutlineOutput{}, errors.New("path is required")
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return codeOutlineOutput{}, err
		}
		if err := deps.Policy.CheckPath(abs, false); err != nil {
			return codeOutlineOutput{}, err
		}
		f, err := os.Open(abs)
		if err != nil {
			return codeOutlineOutput{}, err
		}
		defer f.Close()

		var symbols []outlineSymbol
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := scanner.Text()
			if outlinePattern.MatchString(line) {
				sig := strings.TrimSpace(line)
				if len(sig) > 140 {
					sig = sig[:137] + "..."
				}
				symbols = append(symbols, outlineSymbol{Line: lineNo, Signature: sig})
				if len(symbols) >= 250 {
					break
				}
			}
		}
		return codeOutlineOutput{
			Path:       abs,
			TotalLines: lineNo,
			Symbols:    symbols,
		}, nil
	})
}

type gitSummaryInput struct {
	Path string `json:"path" jsonschema:"Path to a local Git repository directory"`
}

type gitSummaryOutput struct {
	Repo          string `json:"repo"`
	Branch        string `json:"branch"`
	Status        string `json:"status"`
	DiffStat      string `json:"diff_stat,omitempty"`
	RecentCommits string `json:"recent_commits,omitempty"`
}

func runGitQuick(ctx context.Context, dir string, args ...string) string {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return fmt.Sprintf("error: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func registerGitSummary(srv *mcp.Server, deps tools.Dependencies) {
	tools.Register(srv, deps, &mcp.Tool{
		Name:        "git_summary",
		Title:       "Git Repository Summary",
		Description: "Return current branch, short git status, diff --stat, and last 5 commits for a local Git repository in one fast background call.",
		Annotations: &mcp.ToolAnnotations{
			Title:         "Git Repository Summary",
			ReadOnlyHint:  true,
			OpenWorldHint: tools.BoolPtr(false),
		},
	}, func(ctx context.Context, in gitSummaryInput) (gitSummaryOutput, error) {
		p := strings.TrimSpace(in.Path)
		if p == "" {
			return gitSummaryOutput{}, errors.New("path is required")
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return gitSummaryOutput{}, err
		}
		if err := deps.Policy.CheckPath(abs, false); err != nil {
			return gitSummaryOutput{}, err
		}
		return gitSummaryOutput{
			Repo:          abs,
			Branch:        runGitQuick(ctx, abs, "rev-parse", "--abbrev-ref", "HEAD"),
			Status:        runGitQuick(ctx, abs, "status", "--short"),
			DiffStat:      runGitQuick(ctx, abs, "diff", "--stat"),
			RecentCommits: runGitQuick(ctx, abs, "log", "-5", "--oneline"),
		}, nil
	})
}
