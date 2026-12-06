package harness

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/Zn070515/BountyGrid/internal/policy/rules"
)

// DefaultMaxWriteBytes caps a single write when a tool does not set its own
// MaxWriteBytes. It mirrors the egress response limit.
const DefaultMaxWriteBytes int64 = 8 << 20

var (
	// ErrWriteDenied means the requested path is outside the tool's declared
	// write allowlist.
	ErrWriteDenied = errors.New("harness: write path is not allowed")
	// ErrWriteTooLarge means one write exceeded the tool's byte budget.
	ErrWriteTooLarge = errors.New("harness: write exceeds the byte limit")
)

// FileReader is the read-only workspace surface. A read-only tool receives only
// this interface; the concrete *Workspace (which also exposes writes) is not
// reachable from it.
type FileReader interface {
	Name() string
	ReadFile(name string) ([]byte, error)
	Open(name string) (*os.File, error)
}

// FileWriter is the write surface. It is non-nil only for tools whose ToolSpec
// declares WritesFiles, and every mutation must fall under WritePaths.
type FileWriter interface {
	FileReader
	WriteFile(name string, data []byte, perm fs.FileMode) error
	Create(name string) (io.WriteCloser, error)
	MkdirAll(name string, perm fs.FileMode) error
	Remove(name string) error
}

// readOnlyWorkspace hides the mutating methods of *Workspace. Embedding the
// concrete type would promote WriteFile and let a read-only tool write anyway.
type readOnlyWorkspace struct {
	ws *Workspace
}

func (w readOnlyWorkspace) Name() string {
	return w.ws.Name()
}

func (w readOnlyWorkspace) ReadFile(name string) ([]byte, error) {
	return w.ws.ReadFile(name)
}

func (w readOnlyWorkspace) Open(name string) (*os.File, error) {
	return w.ws.Open(name)
}

// scopedWorkspace applies the tool's write allowlist and byte limit before
// every mutation. os.Root still confines all paths to the workspace; this layer
// answers which paths inside that root a particular tool may change.
type scopedWorkspace struct {
	readOnlyWorkspace
	allowed  []string
	maxBytes int64
}

func newScopedWorkspace(ws *Workspace, paths []string, maxBytes int64) (*scopedWorkspace, error) {
	if ws == nil {
		return nil, fmt.Errorf("harness: write scope requires a workspace")
	}
	allowed := make([]string, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			return nil, fmt.Errorf("harness: write path is empty")
		}
		c, err := rules.CanonicalPath(p)
		if err != nil {
			return nil, fmt.Errorf("harness: invalid write path %q: %w", p, err)
		}
		allowed = append(allowed, c)
	}
	if len(allowed) == 0 {
		return nil, fmt.Errorf("%w: tool declares no write paths", ErrWriteDenied)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxWriteBytes
	}
	return &scopedWorkspace{
		readOnlyWorkspace: readOnlyWorkspace{ws: ws},
		allowed:           allowed,
		maxBytes:          maxBytes,
	}, nil
}

// check canonicalizes name and returns the workspace-relative form. Both the
// allowlist decision and the filesystem operation use that same form, so a
// path cannot canonicalize into the allowlist and then be executed as a
// different literal name.
func (w *scopedWorkspace) check(name string) (string, error) {
	if w == nil || w.ws == nil {
		return "", fmt.Errorf("workspace: not open")
	}
	c, err := rules.CanonicalPath(name)
	if err != nil {
		return "", err
	}
	for _, allowed := range w.allowed {
		if rules.PathWithin(allowed, c) {
			return strings.TrimPrefix(c, "/"), nil
		}
	}
	return "", fmt.Errorf("%w: %q", ErrWriteDenied, name)
}

func (w *scopedWorkspace) WriteFile(name string, data []byte, perm fs.FileMode) error {
	rel, err := w.check(name)
	if err != nil {
		return err
	}
	if int64(len(data)) > w.maxBytes {
		return fmt.Errorf("%w: %d bytes > %d", ErrWriteTooLarge, len(data), w.maxBytes)
	}
	return w.ws.WriteFile(rel, data, perm)
}

func (w *scopedWorkspace) Create(name string) (io.WriteCloser, error) {
	rel, err := w.check(name)
	if err != nil {
		return nil, err
	}
	f, err := w.ws.Create(rel)
	if err != nil {
		return nil, err
	}
	return &limitedWriter{file: f, remaining: w.maxBytes, limit: w.maxBytes}, nil
}

func (w *scopedWorkspace) MkdirAll(name string, perm fs.FileMode) error {
	rel, err := w.check(name)
	if err != nil {
		return err
	}
	return w.ws.MkdirAll(rel, perm)
}

func (w *scopedWorkspace) Remove(name string) error {
	rel, err := w.check(name)
	if err != nil {
		return err
	}
	return w.ws.Remove(rel)
}

// limitedWriter enforces the byte limit on streamed writes too; WriteFile alone
// would leave tc.Writes.Create as an unbounded back door.
type limitedWriter struct {
	file      io.WriteCloser
	remaining int64
	limit     int64
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, fmt.Errorf("%w: more than %d bytes", ErrWriteTooLarge, w.limit)
	}
	n, err := w.file.Write(p)
	w.remaining -= int64(n)
	return n, err
}

func (w *limitedWriter) Close() error {
	return w.file.Close()
}
