package setup

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"filippo.io/age"

	"github.com/EugeneShtoka/kith/internal/config"
)

// errPrivateBackupKey is [backup] key holding the private key. Its words never include
// the value: whatever prints or logs a config error must not spread the one thing that
// opens every backup.
var errPrivateBackupKey = errors.New("backup.key: this is the private key; put only the public key " +
	"(age1pq1…) here and keep the private key off this machine (`age-keygen -y` prints its public half)")

// Backups checks [backup]: a public key (never the private one), a readable interval
// or cron expression (not both), at least one backup kept, and a folder kithd can be
// given (a full path); and [backup.media] alike. A folder under /tmp is taken: kithd
// warns about it (daemon.BackupWarning).
func Backups(b config.Backup) error {
	if err := backups(b); err != nil {
		return err
	}
	if err := backups(b.MediaSchedule()); err != nil {
		return fmt.Errorf("[backup.media] %w", err)
	}
	return nil
}

// backups checks one schedule of backups.
func backups(b config.Backup) error {
	if key := strings.TrimSpace(b.Key); key != "" {
		if strings.Contains(strings.ToUpper(key), "AGE-SECRET-KEY-") {
			return errPrivateBackupKey
		}
		if _, err := age.ParseHybridRecipient(key); err != nil {
			return errors.New("backup.key: not a post-quantum age public key (it starts age1pq1…)")
		}
	}
	if _, err := BackupNext(b); err != nil {
		return err
	}
	if b.KeepOrDefault() < 1 {
		return fmt.Errorf("backup.keep %d: keep at least 1", b.KeepOrDefault())
	}
	return backupDir(b.Dir)
}

// backupDir checks [backup] dir: empty, or a full path (or one starting with ~/).
func backupDir(dir string) error {
	if dir == "" || dir == "~" || strings.HasPrefix(dir, "~/") || filepath.IsAbs(dir) {
		return nil
	}
	return fmt.Errorf("backup.dir %q: give a full path (or one starting with ~/)", dir)
}
