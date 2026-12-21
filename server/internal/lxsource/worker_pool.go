package lxsource

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const defaultNodePoolSize = 4

type nodeWorker struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	reader  *bufio.Reader
	dir     string
	running bool
}

func (w *nodeWorker) ensureStartedLocked(dir string) error {
	if w.running && w.cmd != nil && w.cmd.Process != nil {
		return nil
	}
	w.stopLocked()
	cmd := exec.Command("node", filepath.Join(dir, "host.mjs"), "--daemon")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return err
	}
	w.cmd = cmd
	w.stdin = stdin
	w.reader = bufio.NewReaderSize(stdout, 256*1024)
	w.dir = dir
	w.running = true
	return nil
}

func (w *nodeWorker) stopLocked() {
	if w.stdin != nil {
		_ = w.stdin.Close()
		w.stdin = nil
	}
	if w.cmd != nil {
		if w.cmd.Process != nil {
			_ = w.cmd.Process.Kill()
		}
		_ = w.cmd.Wait()
		w.cmd = nil
	}
	w.reader = nil
	w.running = false
}

func (w *nodeWorker) call(ctx context.Context, dir string, reqLine []byte) (*hostResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if err := w.ensureStartedLocked(dir); err != nil {
		return nil, err
	}

	type readRes struct {
		line string
		err  error
	}
	ch := make(chan readRes, 1)
	go func(stdin io.WriteCloser, reader *bufio.Reader) {
		if _, err := stdin.Write(reqLine); err != nil {
			ch <- readRes{err: err}
			return
		}
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				ch <- readRes{err: err}
				return
			}
			if idx := strings.Index(line, "__LX_RESULT__"); idx >= 0 {
				ch <- readRes{line: strings.TrimSpace(line[idx+len("__LX_RESULT__"):])}
				return
			}
		}
	}(w.stdin, w.reader)

	select {
	case <-ctx.Done():
		// Kill stuck worker so it restarts cleanly for the next request.
		w.stopLocked()
		return nil, ctx.Err()
	case rr := <-ch:
		if rr.err != nil {
			w.stopLocked()
			return nil, rr.err
		}
		var out struct {
			OK      bool                       `json:"ok"`
			Sources map[string]json.RawMessage `json:"sources"`
			Result  json.RawMessage            `json:"result"`
			Error   string                     `json:"error"`
		}
		if err := json.Unmarshal([]byte(rr.line), &out); err != nil {
			return nil, fmt.Errorf("lx host decode: %w", err)
		}
		return &hostResult{
			OK:      out.OK,
			Sources: out.Sources,
			Result:  out.Result,
			Error:   out.Error,
		}, nil
	}
}

type nodeWorkerPool struct {
	once    sync.Once
	initErr error
	dir     string
	slots   chan *nodeWorker
	workers []*nodeWorker
}

var globalNodePool = &nodeWorkerPool{}

func (p *nodeWorkerPool) init() error {
	p.once.Do(func() {
		dir, err := os.MkdirTemp("", "auralis-lx-pool-*")
		if err != nil {
			p.initErr = err
			return
		}
		if err := os.WriteFile(filepath.Join(dir, "host.mjs"), hostScript, 0o644); err != nil {
			_ = os.RemoveAll(dir)
			p.initErr = err
			return
		}
		if err := os.WriteFile(filepath.Join(dir, "builtin_search.mjs"), builtinSearchScript, 0o644); err != nil {
			_ = os.RemoveAll(dir)
			p.initErr = err
			return
		}
		p.dir = dir
		p.slots = make(chan *nodeWorker, defaultNodePoolSize)
		p.workers = make([]*nodeWorker, defaultNodePoolSize)
		for i := 0; i < defaultNodePoolSize; i++ {
			w := &nodeWorker{}
			p.workers[i] = w
			p.slots <- w
		}
	})
	return p.initErr
}

func (p *nodeWorkerPool) run(ctx context.Context, payload map[string]any) (*hostResult, error) {
	if err := p.init(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	reqLine := append(b, '\n')

	c2, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	var w *nodeWorker
	select {
	case w = <-p.slots:
	case <-c2.Done():
		return nil, c2.Err()
	}
	defer func() {
		p.slots <- w
	}()

	res, err := w.call(c2, p.dir, reqLine)
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		// One automatic retry on unexpected worker EOF/restart.
		res, err = w.call(c2, p.dir, reqLine)
	}
	return res, err
}
