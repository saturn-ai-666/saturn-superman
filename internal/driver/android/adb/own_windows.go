package adb

import "errors"

// serverProcesses: on Windows Superman tells no server its own (there is no
// Local Network privacy to lose there), so it stops none.
func serverProcesses(port string) ([]process, error) { return nil, errors.ErrUnsupported }

// processList: Windows has no ps, and Superman looks for no other adb
// servers there (OtherServers).
func processList() (string, error) { return "", errors.ErrUnsupported }

func stopProcess(pid int) error { return errors.ErrUnsupported }
