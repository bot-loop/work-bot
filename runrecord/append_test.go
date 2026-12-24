//go:build unix

package runrecord

import (
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/bot-loop/bot-record/record"
)

func TestAppendFailure(t *testing.T) {
	s, err := Span(validRun())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("marshal", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "spans.jsonl")
		if err := Append(path, record.Span{"bot.work_bot.x": math.NaN()}); err == nil {
			t.Error("err = nil")
		}
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("기록 파일이 있음: %v", err)
		}
	})

	t.Run("mkdir", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		// 폴더 자리에 파일이 있으면 만들 수 없다. 뒤이은 열기 오류와 구분하려고 Op를 본다.
		var pathErr *fs.PathError
		if err := Append(filepath.Join(file, "spans.jsonl"), s); !errors.As(err, &pathErr) || pathErr.Op != "mkdir" {
			t.Errorf("err = %v, want mkdir 오류", err)
		}
	})

	t.Run("open", func(t *testing.T) {
		if err := Append(t.TempDir(), s); !errors.Is(err, syscall.EISDIR) {
			t.Errorf("err = %v, want EISDIR", err)
		}
	})

	// 파일 크기 상한을 0으로 낮춰 디스크가 찬 것처럼 쓰기만 실패시킨다.
	t.Run("write", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "spans.jsonl")
		var old syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 0, Max: old.Max}); err != nil {
			t.Fatal(err)
		}
		err := Append(path, s)
		if restoreErr := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); restoreErr != nil {
			t.Fatal(restoreErr)
		}
		if !errors.Is(err, syscall.EFBIG) {
			t.Errorf("err = %v, want EFBIG", err)
		}
	})
}
