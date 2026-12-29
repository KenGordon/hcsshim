package hcsv2

import "errors"

func makeSystemError(system *System, op string, err error) error {
	// Don't double wrap errors
	var e *SystemError
	if errors.As(err, &e) {
		return err
	}

	return &SystemError{
		ID: system.ID(),
		HcsError: HcsError{
			Op:     op,
			Err:    err,
			Events: eventsFromError(err),
		},
	}
}

func makeProcessError(process *Process, op string, err error) error {
	// Don't double wrap errors
	var e *ProcessError
	if errors.As(err, &e) {
		return err
	}
	return &ProcessError{
		Pid:      process.Pid(),
		SystemID: process.SystemID(),
		HcsError: HcsError{
			Op:     op,
			Err:    err,
			Events: eventsFromError(err),
		},
	}
}
