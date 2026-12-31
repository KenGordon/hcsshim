//go:build linux || darwin

package vmmanager

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"

	hcsschema "github.com/Microsoft/hcsshim/internal/hcs/schema2"
	hcs "github.com/Microsoft/hcsshim/internal/hcs/v2"
)

// Live migration is not supported by the OpenVMM backend.

func errMigration(op string) error {
	return fmt.Errorf("%s with OpenVMM: %w", op, errdefs.ErrNotImplemented)
}

func (uvm *UtilityVM) StartWithMigrationOptions(context.Context, *hcs.MigrationConfig) error {
	return errMigration("start as live migration destination")
}

func (uvm *UtilityVM) InitializeLiveMigrationOnSource(context.Context, *hcsschema.MigrationInitializeOptions) error {
	return errMigration("initialize live migration")
}

func (uvm *UtilityVM) StartLiveMigrationOnSource(context.Context, *hcs.MigrationConfig) error {
	return errMigration("start live migration")
}

func (uvm *UtilityVM) StartLiveMigrationTransfer(context.Context, *hcsschema.MigrationTransferOptions) error {
	return errMigration("live migration transfer")
}

func (uvm *UtilityVM) CancelLiveMigration(context.Context, *hcsschema.MigrationCancelOptions) error {
	return errMigration("cancel live migration")
}

func (uvm *UtilityVM) FinalizeLiveMigration(context.Context, *hcsschema.MigrationFinalizedOptions) error {
	return errMigration("finalize live migration")
}

// MigrationNotifications returns a nil channel; no notifications are sent.
func (uvm *UtilityVM) MigrationNotifications() <-chan hcsschema.OperationSystemMigrationNotificationInfo {
	return nil
}
