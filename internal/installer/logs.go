package installer

import (
	"fmt"
	"os"
)

type LogSkip struct {
	Path, Reason string
}

type LogCleanup struct {
	Files   int
	Bytes   int64
	Skipped []LogSkip
}

// ClearLogs truncates recognized logs in place so running O_APPEND writers
// retain their file handles and can continue logging. The caller confirms the
// operation; configurations, credentials and shared files are never targets.
func (e *Engine) ClearLogs() (LogCleanup, error) {
	e.defaults()
	result := LogCleanup{Skipped: []LogSkip{}}
	release, err := e.acquire()
	if err != nil {
		return result, err
	}
	defer release()
	if pending, err := e.RecoveryPlan(); err != nil {
		return result, err
	} else if pending != nil {
		return result, failure(6, "发现待恢复安装事务，请先完成恢复再清理日志")
	}
	components, err := e.components()
	if err != nil {
		return result, err
	}
	shares, err := e.protectedShares()
	if err != nil {
		return result, err
	}
	for _, component := range components {
		for _, path := range component.Logs {
			bytes, err := e.clearLog(path, shares)
			if err != nil {
				result.Skipped = append(result.Skipped, LogSkip{path, err.Error()})
				continue
			}
			if bytes > 0 {
				result.Files++
				result.Bytes += bytes
			}
		}
	}
	return result, nil
}

func (e *Engine) clearLog(path string, shares []string) (int64, error) {
	if err := e.validateDeletion(path, shares); err != nil {
		return 0, err
	}
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// Open without O_TRUNC or O_CREATE. Check the opened file before changing
	// it, including if a path has been replaced since enumeration.
	file, err := os.OpenFile(path, os.O_WRONLY, 0)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return 0, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return 0, fmt.Errorf("日志文件已变化，请重试：%s", path)
	}
	if err := e.validateDeletion(path, shares); err != nil {
		return 0, err
	}
	if opened.Size() == 0 {
		return 0, nil
	}
	if err := file.Truncate(0); err != nil {
		return 0, err
	}
	return opened.Size(), nil
}
