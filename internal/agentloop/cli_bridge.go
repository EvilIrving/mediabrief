package agentloop

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
)

// CLIStatus describes the local availability of an external Coding Agent CLI.
type CLIStatus struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Binary    string `json:"binary"`
	Installed bool   `json:"installed"`
	Path      string `json:"path,omitempty"`
}

type cliDescriptor struct {
	ID     string
	Name   string
	Binary string
	Args   func(prompt string) []string
}

var supportedExternalCLIs = []cliDescriptor{
	{
		ID:     "claude",
		Name:   "Claude Code",
		Binary: "claude",
		Args: func(prompt string) []string {
			return []string{"-p", prompt, "--output-format", "text"}
		},
	},
	{
		ID:     "codex",
		Name:   "Codex CLI",
		Binary: "codex",
		Args: func(prompt string) []string {
			return []string{"exec", prompt}
		},
	},
	{
		ID:     "pi",
		Name:   "Pi Coding Agent",
		Binary: "pi",
		Args: func(prompt string) []string {
			return []string{"-p", prompt}
		},
	},
	{
		ID:     "opencode",
		Name:   "OpenCode",
		Binary: "opencode",
		Args: func(prompt string) []string {
			return []string{"run", prompt}
		},
	},
}

// DetectCLIs checks PATH for locally installed Coding Agent CLIs
// (claude, codex, pi, opencode).
func DetectCLIs() []CLIStatus {
	return detectCLIsWithLookup(exec.LookPath)
}

func detectCLIsWithLookup(lookPath func(string) (string, error)) []CLIStatus {
	out := make([]CLIStatus, 0, len(supportedExternalCLIs))
	for _, spec := range supportedExternalCLIs {
		st := CLIStatus{
			ID:     spec.ID,
			Name:   spec.Name,
			Binary: spec.Binary,
		}
		if p, err := lookPath(spec.Binary); err == nil && strings.TrimSpace(p) != "" {
			st.Installed = true
			st.Path = p
		}
		out = append(out, st)
	}
	return out
}

// CLIRunner delegates tricky media exploration tasks to an installed external
// Coding Agent CLI with a MediaBrief-tailored prompt and clean process-group cancellation.
type CLIRunner struct {
	lookPath func(string) (string, error)
}

// NewCLIRunner returns a runner using os/exec.LookPath.
func NewCLIRunner() *CLIRunner {
	return &CLIRunner{lookPath: exec.LookPath}
}

// BuildCommand resolves the external CLI binary and builds the tailored argv.
func (r *CLIRunner) BuildCommand(cliID, userPrompt string) (binary string, args []string, err error) {
	id := strings.ToLower(strings.TrimSpace(cliID))
	for _, spec := range supportedExternalCLIs {
		if spec.ID == id {
			lookup := r.lookPath
			if lookup == nil {
				lookup = exec.LookPath
			}
			binPath, lErr := lookup(spec.Binary)
			if lErr != nil {
				return "", nil, fmt.Errorf("external CLI %q (%s) is not installed on PATH", spec.ID, spec.Binary)
			}
			fullPrompt := ExternalCLISystemPrompt(userPrompt)
			return binPath, spec.Args(fullPrompt), nil
		}
	}
	return "", nil, fmt.Errorf("unsupported external CLI %q (supported: claude, codex, pi, opencode)", cliID)
}

// Run executes the selected external Coding Agent CLI, streaming stdout chunks
// to onDelta and tearing down the entire process group if ctx is canceled.
func (r *CLIRunner) Run(ctx context.Context, cliID, userPrompt, workDir string, onDelta func(string)) (string, error) {
	binPath, args, err := r.BuildCommand(cliID, userPrompt)
	if err != nil {
		return "", err
	}
	return runStreamingCommand(ctx, binPath, args, workDir, onDelta)
}

func runStreamingCommand(ctx context.Context, binPath string, args []string, workDir string, onDelta func(string)) (string, error) {
	cmd := exec.Command(binPath, args...)
	if strings.TrimSpace(workDir) != "" {
		cmd.Dir = workDir
	}
	configureSubprocess(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("attach stdout: %w", err)
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", binPath, err)
	}

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			killSubprocess(cmd)
		case <-done:
		}
	}()

	var (
		outBuf strings.Builder
		wg     sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		br := bufio.NewReaderSize(stdout, 32*1024)
		for {
			line, rErr := br.ReadString('\n')
			if len(line) > 0 {
				outBuf.WriteString(line)
				if onDelta != nil {
					onDelta(line)
				}
			}
			if rErr != nil {
				if rErr != io.EOF {
					return
				}
				return
			}
		}
	}()

	wg.Wait()
	waitErr := cmd.Wait()
	close(done)

	if ctx.Err() != nil {
		return outBuf.String(), ctx.Err()
	}
	if waitErr != nil {
		errText := strings.TrimSpace(stderrBuf.String())
		if errText != "" {
			return outBuf.String(), fmt.Errorf("%s failed: %w (%s)", binPath, waitErr, truncateText(errText, 300))
		}
		return outBuf.String(), fmt.Errorf("%s failed: %w", binPath, waitErr)
	}
	return strings.TrimSpace(outBuf.String()), nil
}
