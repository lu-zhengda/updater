package installer_test

import (
	"context"

	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/installer"
)

func init() {
	installer.BackupManager = func(ctx context.Context, runner checker.CmdRunner, dir, app string, restore bool) error {
		m := backup.NewManager(dir, 1, runner)
		if restore {
			return m.Restore(ctx, "Fixture")
		}
		return m.Backup(ctx, "Fixture", "com.example.fixture", "1.0", app)
	}
}
