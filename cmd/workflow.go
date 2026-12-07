package cmd

// This file contains the supported v2 command surface.  The older command
// implementations remain in the source tree only for migration safety; they
// are intentionally not attached to the root command.

import (
	"archive/tar"
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"acrynite-cli/internal/backup"
	"acrynite-cli/internal/catalog"
	"acrynite-cli/internal/database"
	"acrynite-cli/internal/location"
	"acrynite-cli/internal/provider"
	"acrynite-cli/internal/restore"
	"acrynite-cli/internal/wal"
	"acrynite-cli/utils"

	"github.com/spf13/cobra"
)

var (
	flowHost, flowUser, flowDatabase, flowPassword, flowSSLMode, flowDumpPath string
	flowPort                                                                  int
	flowFormat                                                                string
)

var databaseCmd = &cobra.Command{Use: "database", Short: "Manage registered PostgreSQL databases"}
var databaseRegisterCmd = &cobra.Command{
	Use: "register <name>", Short: "Register a PostgreSQL connection profile", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if flowHost == "" || flowUser == "" || flowDatabase == "" {
			return fmt.Errorf("--host, --username, and --database are required")
		}
		if flowPort == 0 {
			flowPort = 5432
		}
		cfg := database.NewDBConfig(args[0], "postgres", flowHost, flowPort, flowUser, flowPassword, flowDatabase, flowSSLMode)
		cfg.DumpPath = flowDumpPath
		m, err := database.GetConfigManager()
		if err != nil {
			return err
		}
		if err := m.Register(cfg); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Registered PostgreSQL database %q. Test it with: acrynite database test-connection %s\n", args[0], args[0])
		return nil
	},
}
var databaseListCmd = &cobra.Command{Use: "list", Short: "List registered PostgreSQL databases", RunE: func(cmd *cobra.Command, args []string) error {
	m, err := database.GetConfigManager()
	if err != nil {
		return err
	}
	items := m.List()
	if flowFormat == "json" {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(items)
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tHOST\tPORT\tDATABASE\tSTATUS")
	for _, item := range items {
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", item.Name, item.Host, item.Port, item.Database, databaseStatus(item.IsActive))
	}
	return w.Flush()
}}
var databaseShowCmd = &cobra.Command{Use: "show <name>", Short: "Show safe database profile details", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	m, err := database.GetConfigManager()
	if err != nil {
		return err
	}
	item, err := m.Get(args[0])
	if err != nil {
		return err
	}
	if flowFormat == "json" {
		safe := struct {
			Name, Host, User, Database, SSLMode string
			Port                                int
		}{item.Name, item.Host, item.User, item.Database, item.SSLMode, item.Port}
		return json.NewEncoder(cmd.OutOrStdout()).Encode(safe)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Name: %s\nHost: %s\nPort: %d\nUsername: %s\nDatabase: %s\nSSL mode: %s\n", item.Name, item.Host, item.Port, item.User, item.Database, item.SSLMode)
	return nil
}}
var databaseTestCmd = &cobra.Command{Use: "test-connection <name>", Short: "Test a PostgreSQL connection", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	m, err := database.GetConfigManager()
	if err != nil {
		return err
	}
	if err = m.TestConnection(args[0]); err != nil {
		return err
	}
	fmt.Fprintln(cmd.OutOrStdout(), "Connection successful")
	return nil
}}

var (
	storageProvider, storageBucket, storagePrefix, storageRegion, storageEndpoint, storageAccessKey, storageSecretKey string
)
var storageCmd = &cobra.Command{Use: "storage", Short: "Manage registered S3 storage profiles"}
var storageRegisterCmd = &cobra.Command{Use: "register <name>", Short: "Register an S3 destination", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	if storageProvider != "s3" {
		return fmt.Errorf("only --provider s3 is supported")
	}
	if storageBucket == "" {
		return fmt.Errorf("--bucket is required")
	}
	if storageRegion == "" {
		storageRegion = "us-east-1"
	}
	if (storageAccessKey == "") != (storageSecretKey == "") {
		return fmt.Errorf("--access-key and --secret-key must be supplied together")
	}
	m, err := provider.GetConfigManager()
	if err != nil {
		return err
	}
	if m.Exists(args[0]) {
		return fmt.Errorf("storage profile %q already exists", args[0])
	}
	if storageAccessKey != "" {
		secrets, err := provider.NewSecretStore()
		if err != nil {
			return err
		}
		if err = secrets.Set(args[0]+":access_key", storageAccessKey); err != nil {
			return err
		}
		if err = secrets.Set(args[0]+":secret_key", storageSecretKey); err != nil {
			return err
		}
	}
	cfg := &provider.Config{Name: args[0], Type: provider.TypeS3, Region: storageRegion, Bucket: storageBucket, Prefix: strings.Trim(storagePrefix, "/"), Endpoint: storageEndpoint, Status: provider.StatusUnverified}
	if err = m.Register(cfg); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Registered S3 storage %q at s3://%s/%s\n", args[0], storageBucket, strings.Trim(storagePrefix, "/"))
	return nil
}}
var storageListCmd = &cobra.Command{Use: "list", Short: "List registered S3 storage", RunE: func(cmd *cobra.Command, args []string) error {
	m, err := provider.GetConfigManager()
	if err != nil {
		return err
	}
	list := m.List()
	filtered := make([]*provider.Config, 0, len(list))
	for _, v := range list {
		if v.Type == provider.TypeS3 {
			filtered = append(filtered, v)
		}
	}
	if flowFormat == "json" {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(filtered)
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tBUCKET\tPREFIX\tREGION\tSTATUS")
	for _, v := range filtered {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", v.Name, v.Bucket, v.Prefix, v.Region, v.Status)
	}
	return w.Flush()
}}

var backupDatabase, backupType, backupStorage, backupPathV2, backupLabel, backupListType, backupListStorage, backupListStatus string
var backupLimit int
var backupCmd = &cobra.Command{Use: "backup", Short: "Run and inspect PostgreSQL backups"}
var backupRunV2Cmd = &cobra.Command{Use: "run", Short: "Run a one-time backup", RunE: runBackupV2}
var backupListV2Cmd = &cobra.Command{Use: "list", Short: "List individual backup runs", RunE: runBackupListV2}

type validationSummary struct {
	OK      bool     `json:"ok"`
	Reasons []string `json:"reasons,omitempty"`
}

// backupShowOutput inlines the manifest fields and adds a validation summary.
type backupShowOutput struct {
	*catalog.Manifest
	Validation validationSummary `json:"validation"`
}

var backupShowV2Cmd = &cobra.Command{Use: "show <backup-id>", Short: "Show one backup manifest and its validation status", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	c, err := catalog.NewManager()
	if err != nil {
		return err
	}
	v, err := c.GetBackup(args[0])
	if err != nil {
		return err
	}
	// Metadata-only validation: cheap and offline. Full integrity/WAL checks live in
	// 'backup verify', which has to fetch the artifact.
	summary := validationSummary{OK: true}
	if verr := v.Validate(); verr != nil {
		summary.OK = false
		summary.Reasons = []string{verr.Error()}
	}
	if flowFormat == "json" {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(backupShowOutput{Manifest: v, Validation: summary})
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Backup ID:    %s\n", v.ID)
	fmt.Fprintf(out, "Database:     %s\n", v.Database)
	fmt.Fprintf(out, "Type:         %s\n", v.Type)
	fmt.Fprintf(out, "Status:       %s\n", v.Status)
	if v.Label != "" {
		fmt.Fprintf(out, "Label:        %s\n", v.Label)
	}
	fmt.Fprintf(out, "Started:      %s\n", v.StartedAt.Format(time.RFC3339))
	if !v.CompletedAt.IsZero() {
		fmt.Fprintf(out, "Completed:    %s\n", v.CompletedAt.Format(time.RFC3339))
	}
	fmt.Fprintf(out, "Size:         %d bytes\n", v.SizeBytes)
	fmt.Fprintf(out, "Checksum:     %s\n", orNone(v.Checksum))
	fmt.Fprintf(out, "Storage:      %s\n", displayStorage(v.Storage))
	if v.PostgresVersion != "" {
		fmt.Fprintf(out, "PG version:   %s\n", v.PostgresVersion)
	}
	if v.ClusterIdentifier != "" {
		fmt.Fprintf(out, "Cluster ID:   %s\n", v.ClusterIdentifier)
	}
	if v.Timeline != "" {
		fmt.Fprintf(out, "Timeline:     %s\n", v.Timeline)
	}
	if v.StartLSN != "" || v.EndLSN != "" {
		fmt.Fprintf(out, "WAL range:    %s .. %s\n", orNone(v.StartLSN), orNone(v.EndLSN))
	}
	if v.WALStorage != nil {
		fmt.Fprintf(out, "WAL storage:  %s\n", displayStorage(*v.WALStorage))
	}
	if len(v.Contents) > 0 {
		fmt.Fprintf(out, "Contents:     %s\n", strings.Join(v.Contents, ", "))
	}
	if v.Error != "" {
		fmt.Fprintf(out, "Error:        %s\n", v.Error)
	}
	status := "VALID"
	if !summary.OK {
		status = "INVALID"
	}
	fmt.Fprintf(out, "Validation:   %s", status)
	if len(summary.Reasons) > 0 {
		fmt.Fprintf(out, " (%s)", strings.Join(summary.Reasons, "; "))
	}
	fmt.Fprintln(out)
	if summary.OK {
		fmt.Fprintf(out, "Run 'acrynite backup verify %s' for a full integrity and WAL check.\n", v.ID)
	}
	return nil
}}

var backupVerifySkipWAL bool
var backupVerifyV2Cmd = &cobra.Command{Use: "verify <backup-id>", Short: "Verify a backup's integrity, completeness and WAL continuity", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	c, err := catalog.NewManager()
	if err != nil {
		return err
	}
	m, err := c.GetBackup(args[0])
	if err != nil {
		return err
	}
	report := verifyBackup(m, verifyOptions{wal: !backupVerifySkipWAL})
	if flowFormat == "json" {
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(report); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(cmd.OutOrStdout(), report.String())
	}
	if !report.OK {
		return fmt.Errorf("backup %s failed verification", m.ID)
	}
	return nil
}}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func runBackupV2(cmd *cobra.Command, _ []string) error {
	if backupDatabase == "" || backupType == "" {
		return fmt.Errorf("--database and --type are required")
	}
	if backupType != catalog.TypeLogical && backupType != catalog.TypePhysical {
		return fmt.Errorf("--type must be physical or logical")
	}
	if (backupStorage == "") == (backupPathV2 == "") {
		return fmt.Errorf("provide exactly one of --storage or --path")
	}
	dbMgr, err := database.GetConfigManager()
	if err != nil {
		return err
	}
	dbCfg, err := dbMgr.Get(backupDatabase)
	if err != nil {
		return err
	}
	if dbCfg.Type != "postgres" {
		return fmt.Errorf("database %q is not PostgreSQL", backupDatabase)
	}
	c, err := catalog.NewManager()
	if err != nil {
		return err
	}
	id := backupID()
	manifest := &catalog.Manifest{ID: id, Type: backupType, Status: catalog.StatusPending, Database: backupDatabase, Label: backupLabel, StartedAt: time.Now().UTC()}
	var loc *location.Config
	var destDir string
	if backupStorage != "" {
		var locator catalog.StorageLocator
		loc, locator, err = storageLocation(backupStorage)
		if err != nil {
			return err
		}
		manifest.Storage = locator
		destDir = filepath.Join(os.TempDir(), "acrynite", id)
	} else {
		// Record an absolute path so restores work from any working directory.
		if destDir, err = filepath.Abs(backupPathV2); err != nil {
			return err
		}
		manifest.Storage = catalog.StorageLocator{Provider: "local", Artifact: ""}
	}
	if err = os.MkdirAll(destDir, 0755); err != nil {
		return fmt.Errorf("create backup staging directory: %w", err)
	}
	if err = c.PutBackup(manifest); err != nil {
		return err
	}
	fail := func(e error) error {
		manifest.Status = catalog.StatusFailed
		manifest.Error = e.Error()
		manifest.CompletedAt = time.Now().UTC()
		_ = c.PutBackup(manifest)
		return e
	}
	if db, openErr := database.ConnectPostgresDB(dbCfg.ConnectionString()); openErr == nil {
		_ = db.QueryRow("SHOW server_version").Scan(&manifest.PostgresVersion)
		_ = db.QueryRow("SELECT system_identifier::text FROM pg_control_system()").Scan(&manifest.ClusterIdentifier)
		_ = db.Close()
	}
	// The work is about to start: record running so an interrupted run is visible as
	// such and can later be reconciled to incomplete.
	manifest.Status = catalog.StatusRunning
	if err = c.PutBackup(manifest); err != nil {
		return err
	}
	var artifact string
	if backupType == catalog.TypeLogical {
		artifact = filepath.Join(destDir, id+".sql")
		err = backup.PerformPostgresDump(dbCfg, artifact)
	} else {
		var meta backup.BaseBackupMeta
		artifact, meta, err = backup.PerformBaseBackupWithMeta(dbCfg, backupDatabase, destDir)
		if err == nil {
			renamed := filepath.Join(destDir, id+".tar")
			err = os.Rename(artifact, renamed)
			artifact = renamed
		}
		manifest.StartLSN = meta.StartLSN
		manifest.EndLSN = meta.EndLSN
		if meta.Timeline != "" {
			manifest.Timeline = meta.Timeline
		}
	}
	if err != nil {
		return fail(err)
	}
	info, err := os.Stat(artifact)
	if err != nil {
		return fail(err)
	}
	manifest.SizeBytes = info.Size()

	// Checksum and completeness: the run is only trustworthy once the artifact exists,
	// is non-empty, carries every required file, and has an integrity digest recorded.
	sum, err := utils.SHA256File(artifact)
	if err != nil {
		return fail(fmt.Errorf("checksum backup artifact: %w", err))
	}
	manifest.Checksum = "sha256:" + sum
	if backupType == catalog.TypePhysical {
		members, merr := tarMemberNames(artifact)
		if merr != nil {
			return fail(merr)
		}
		manifest.Contents = members
		if merr := requirePhysicalMembers(members); merr != nil {
			return fail(merr)
		}
	} else {
		if manifest.SizeBytes == 0 {
			return fail(fmt.Errorf("logical backup produced an empty file"))
		}
		manifest.Contents = []string{"postgresql SQL dump"}
	}
	if loc != nil {
		ref, uploadErr := loc.UploadBackup(artifact, backupDatabase)
		if uploadErr != nil {
			return fail(uploadErr)
		}
		manifest.Storage.Artifact = ref.Identifier
		_ = os.Remove(artifact)
		_ = os.Remove(destDir)
	} else {
		manifest.Storage.Artifact = artifact
	}
	if walCfg, walErr := c.GetWAL(backupDatabase); walErr == nil {
		manifest.WALStorage = &walCfg.Storage
	}
	manifest.Status = catalog.StatusCompleted
	manifest.CompletedAt = time.Now().UTC()
	if err = writeManifest(manifest, loc); err != nil {
		return err
	}
	if err = c.PutBackup(manifest); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Backup completed: %s (%s)\n", id, backupType)
	return nil
}

func runBackupListV2(cmd *cobra.Command, _ []string) error {
	if backupDatabase == "" {
		return fmt.Errorf("--database is required")
	}
	c, err := catalog.NewManager()
	if err != nil {
		return err
	}
	// Surface any interrupted runs as incomplete before listing.
	_, _ = c.ReconcileRunning(catalog.DefaultRunningGrace)
	items := c.ListBackups(backupDatabase, backupListType, backupListStatus, backupListStorage, backupLimit)
	if flowFormat == "json" {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(items)
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "BACKUP ID\tTYPE\tCREATED\tSTORAGE\tSTATUS\tSIZE")
	for _, v := range items {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\n", v.ID, v.Type, v.StartedAt.Format(time.RFC3339), displayStorage(v.Storage), v.Status, v.SizeBytes)
	}
	return w.Flush()
}

var scheduleDatabase, scheduleType, scheduleInterval, scheduleStorage, schedulePath string
var scheduleCmd = &cobra.Command{Use: "schedule", Short: "Manage PostgreSQL backup schedules"}
var scheduleCreateCmd = &cobra.Command{Use: "create <schedule-name>", Short: "Create a recurring backup schedule", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
	if scheduleDatabase == "" || scheduleType == "" || scheduleInterval == "" {
		return fmt.Errorf("--database, --type, and --interval are required")
	}
	if scheduleType != catalog.TypeLogical && scheduleType != catalog.TypePhysical {
		return fmt.Errorf("--type must be physical or logical")
	}
	if (scheduleStorage == "") == (schedulePath == "") {
		return fmt.Errorf("provide exactly one of --storage or --path")
	}
	d, err := time.ParseDuration(scheduleInterval)
	if err != nil || d <= 0 {
		return fmt.Errorf("--interval must be a positive Go duration such as 24h or 168h")
	}
	m, err := catalog.NewManager()
	if err != nil {
		return err
	}
	s := &catalog.Schedule{Name: args[0], Database: scheduleDatabase, Type: scheduleType, Interval: d, Path: schedulePath, Enabled: true, CreatedAt: time.Now().UTC(), NextRunAt: time.Now().UTC().Add(d)}
	if scheduleStorage != "" {
		_, l, err := storageLocation(scheduleStorage)
		if err != nil {
			return err
		}
		s.Storage = &l
	}
	if err = m.PutSchedule(s); err != nil {
		return err
	}
	// The daemon executes due schedules in a separate process so schedules keep
	// running after this command exits.
	if exe, exeErr := os.Executable(); exeErr == nil {
		daemon := exec.Command(exe, "schedule", "daemon")
		if startErr := daemon.Start(); startErr != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: schedule daemon was not started: %v\n", startErr)
		}
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Created schedule %q. The scheduler daemon will run it every %s.\n", args[0], d)
	return nil
}}
var scheduleListDatabase, scheduleListStatus string
var scheduleListCmd = &cobra.Command{Use: "list", Short: "List recurring schedules", RunE: func(cmd *cobra.Command, args []string) error {
	m, err := catalog.NewManager()
	if err != nil {
		return err
	}
	list := m.ListSchedules(scheduleListDatabase, scheduleListStatus)
	if flowFormat == "json" {
		return json.NewEncoder(cmd.OutOrStdout()).Encode(list)
	}
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tDATABASE\tTYPE\tINTERVAL\tDESTINATION\tSTATUS\tNEXT RUN")
	for _, s := range list {
		where := s.Path
		if s.Storage != nil {
			where = displayStorage(*s.Storage)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Name, s.Database, s.Type, s.Interval, where, databaseStatus(s.Enabled), s.NextRunAt.Format(time.RFC3339))
	}
	return w.Flush()
}}
var scheduleDaemonCmd = &cobra.Command{Use: "daemon", Hidden: true, RunE: runScheduleDaemonV2}

func runScheduleDaemonV2(cmd *cobra.Command, _ []string) error {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		if err := runDueSchedules(cmd); err != nil {
			fmt.Fprintln(cmd.ErrOrStderr(), "schedule daemon:", err)
		}
		<-ticker.C
	}
}

func runDueSchedules(cmd *cobra.Command) error {
	m, err := catalog.NewManager()
	if err != nil {
		return err
	}
	for _, s := range m.ListSchedules("", "enabled") {
		if time.Now().UTC().Before(s.NextRunAt) {
			continue
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		args := []string{"backup", "run", "--database", s.Database, "--type", s.Type, "--name", s.Name}
		if s.Storage != nil {
			args = append(args, "--storage", s.Storage.Profile)
		} else {
			args = append(args, "--path", s.Path)
		}
		output, runErr := exec.Command(exe, args...).CombinedOutput()
		s.LastRunAt = time.Now().UTC()
		s.NextRunAt = s.LastRunAt.Add(s.Interval)
		if runErr != nil {
			s.LastError = strings.TrimSpace(string(output))
		} else {
			s.LastError = ""
		}
		if err := m.UpdateSchedule(s); err != nil {
			return err
		}
	}
	return nil
}

var walStorage, walPath, walPushFile, walPushName string
var walCmd = &cobra.Command{Use: "wal", Short: "Configure PostgreSQL WAL archiving"}
var walEnableCmd = &cobra.Command{Use: "enable <registered-database-or-cluster>", Short: "Enable cluster-level WAL archiving to S3 or a local directory", Long: `Enable cluster-level WAL archiving to S3 (--storage) or a local directory (--path).

Run with sudo on the PostgreSQL host and Acrynite will offer to grant the registered role the
permissions it needs, give the postgres user access to the WAL directory, and restart PostgreSQL.
Each step asks first; --yes accepts them all.`, Args: cobra.ExactArgs(1), RunE: runWALEnableV2}
var walStatusCmd = &cobra.Command{Use: "status <registered-database-or-cluster>", Short: "Show WAL archive status", Args: cobra.ExactArgs(1), RunE: runWALStatusV2}
var walPushCmd = &cobra.Command{Use: "push <registered-database-or-cluster>", Hidden: true, Args: cobra.ExactArgs(1), RunE: runWALPushV2}

func runWALEnableV2(cmd *cobra.Command, args []string) error {
	if (walStorage == "") == (walPath == "") {
		return fmt.Errorf("exactly one of --storage or --path is required")
	}
	var locator catalog.StorageLocator
	if walPath != "" {
		abs, absErr := filepath.Abs(walPath)
		if absErr != nil {
			return absErr
		}
		if mkErr := os.MkdirAll(filepath.Join(abs, "wal"), 0755); mkErr != nil {
			return fmt.Errorf("create WAL directory: %w", mkErr)
		}
		locator = catalog.StorageLocator{Provider: "local", Artifact: abs}
	} else {
		var locErr error
		_, locator, locErr = storageLocation(walStorage)
		if locErr != nil {
			return locErr
		}
	}
	dbm, err := database.GetConfigManager()
	if err != nil {
		return err
	}
	cfg, err := dbm.Get(args[0])
	if err != nil {
		return err
	}
	db, err := database.ConnectPostgresDB(cfg.ConnectionString())
	if err != nil {
		return err
	}
	defer db.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	archiveCommand := buildDatabaseArchiveCommand(exe, wd, args[0])
	admin := localAdmin(cfg)
	restart, err := wal.EnableArchive(db, archiveCommand, "5min")
	if err != nil && admin && wal.IsPermissionDenied(err) {
		if grantErr := offerWALGrants(cmd, db, cfg); grantErr != nil {
			return fmt.Errorf("%w\n%v", err, grantErr)
		}
		restart, err = wal.EnableArchive(db, archiveCommand, "5min")
	}
	if err != nil {
		if !admin && localServer(cfg) && wal.IsPermissionDenied(err) {
			return fmt.Errorf("%w\nRerun with sudo and Acrynite can grant these permissions for you", err)
		}
		return err
	}
	c, err := catalog.NewManager()
	if err != nil {
		return err
	}
	if err = c.PutWAL(&catalog.WALConfig{Database: args[0], Storage: locator, EnabledAt: time.Now().UTC()}); err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "WAL archiving configured for %s to %s\n", args[0], displayStorage(locator))
	if !admin {
		if restart {
			fmt.Fprintln(out, "Restart PostgreSQL to apply the WAL archiving settings (for example: sudo systemctl restart postgresql).")
		}
		return nil
	}
	walDir := ""
	if walPath != "" {
		walDir = filepath.Join(locator.Artifact, "wal")
	}
	problems := prepareArchiverAccess(cmd, exe, wd, walDir)
	if !restart {
		return nil
	}
	var clusterName string
	_ = db.QueryRow("SHOW cluster_name").Scan(&clusterName)
	service := postgresServiceName(clusterName)
	if len(problems) > 0 {
		fmt.Fprintf(out, "Not restarting PostgreSQL yet. After fixing the access problems, restart it with: sudo systemctl restart %s\n", service)
		return nil
	}
	if !confirm(cmd, fmt.Sprintf("PostgreSQL must restart to start archiving WAL; this briefly disconnects all clients. Restart %s now?", service)) {
		fmt.Fprintf(out, "Restart PostgreSQL later to start archiving: sudo systemctl restart %s\n", service)
		return nil
	}
	if err := restartPostgres(cfg, service); err != nil {
		return err
	}
	fmt.Fprintf(out, "PostgreSQL restarted; WAL archiving is active. Check progress with: acrynite wal status %s\n", args[0])
	return nil
}
func runWALPushV2(cmd *cobra.Command, args []string) error {
	if walPushFile == "" || walPushName == "" {
		return fmt.Errorf("--file and --name are required")
	}
	c, err := catalog.NewManager()
	if err != nil {
		return err
	}
	wcfg, err := c.GetWAL(args[0])
	if err != nil {
		return fmt.Errorf("WAL is not configured for %q: %w", args[0], err)
	}
	loc, err := locationFromLocator(wcfg.Storage)
	if err != nil {
		return err
	}
	loc.Database = args[0]
	_, err = wal.ArchiveFile(loc, walPushFile, walPushName)
	return err
}
func runWALStatusV2(cmd *cobra.Command, args []string) error {
	dbm, err := database.GetConfigManager()
	if err != nil {
		return err
	}
	cfg, err := dbm.Get(args[0])
	if err != nil {
		return err
	}
	db, err := database.ConnectPostgresDB(cfg.ConnectionString())
	if err != nil {
		return err
	}
	defer db.Close()
	var mode, command, lastOK, lastFailed string
	var count int64
	if err = db.QueryRow("SHOW archive_mode").Scan(&mode); err != nil {
		return err
	}
	_ = db.QueryRow("SHOW archive_command").Scan(&command)
	_ = db.QueryRow("SELECT COALESCE(last_archived_wal,''), COALESCE(last_failed_wal,''), failed_count FROM pg_stat_archiver").Scan(&lastOK, &lastFailed, &count)
	fmt.Fprintf(cmd.OutOrStdout(), "Archive mode: %s\nArchive command: %s\nLast successful WAL: %s\nLast failed WAL: %s\nFailed count: %d\n", mode, command, lastOK, lastFailed, count)
	c, err := catalog.NewManager()
	if err == nil {
		if w, err := c.GetWAL(args[0]); err == nil {
			fmt.Fprintf(cmd.OutOrStdout(), "Configured destination: %s\n", displayStorage(w.Storage))
		}
	}
	return nil
}

var recoveryDatabase string
var recoveryPointsCmd = &cobra.Command{Use: "recovery-points", Short: "Inspect physical-backup recovery coverage"}
var recoveryPointsListCmd = &cobra.Command{Use: "list", Short: "List known physical recovery points", RunE: func(cmd *cobra.Command, args []string) error {
	if recoveryDatabase == "" {
		return fmt.Errorf("--database is required")
	}
	c, err := catalog.NewManager()
	if err != nil {
		return err
	}
	_, _ = c.ReconcileRunning(catalog.DefaultRunningGrace)
	items := c.ListBackups(recoveryDatabase, catalog.TypePhysical, catalog.StatusCompleted, "", 0)
	if len(items) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "No completed physical backups are catalogued.")
		return nil
	}
	fmt.Fprintln(cmd.OutOrStdout(), "BASE BACKUP\tCONSISTENT AT\tWAL DESTINATION\tRECOVERY STATUS")
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
	for _, v := range items {
		walDest := "not configured"
		state := "base backup only; WAL continuity has not been verified"
		if v.WALStorage != nil {
			walDest = displayStorage(*v.WALStorage)
			state = "WAL destination configured; use restore plan before recovery"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", v.ID, v.CompletedAt.Format(time.RFC3339), walDest, state)
	}
	return w.Flush()
}}

var restoreBackupID, restoreDatabase, restoreTarget, restoreTargetTime, restoreTargetDatabase, restoreContainerName, restorePublishPort string
var restoreLatest bool
var restoreSkipVerify bool
var restoreForce bool
var restoreKeepOnFailure bool
var restoreReportFile string
var restoreCmd = &cobra.Command{Use: "restore", Short: "Plan and run safe PostgreSQL restores"}
var restorePlanCmd = &cobra.Command{Use: "plan", Short: "Preview a restore plan", RunE: runRestorePlan}
var restoreRunCmd = &cobra.Command{Use: "run", Short: "Run a logical restore or prepare a physical Docker recovery", RunE: runRestoreRun}

func selectRestoreBackup() (*catalog.Manifest, error) {
	c, err := catalog.NewManager()
	if err != nil {
		return nil, err
	}
	// Quarantine interrupted runs so they are never selected as a recovery point.
	_, _ = c.ReconcileRunning(catalog.DefaultRunningGrace)
	if restoreBackupID != "" && restoreLatest {
		return nil, fmt.Errorf("--backup-id and --latest are mutually exclusive")
	}
	if restoreBackupID != "" {
		return c.GetBackup(restoreBackupID)
	}
	if restoreDatabase == "" {
		return nil, fmt.Errorf("--database is required when --backup-id is not supplied")
	}
	if !restoreLatest && restoreTargetTime == "" {
		return nil, fmt.Errorf("provide --latest or --target-time when selecting a physical backup automatically")
	}
	items := c.ListBackups(restoreDatabase, catalog.TypePhysical, catalog.StatusCompleted, "", 0)
	if len(items) == 0 {
		return nil, fmt.Errorf("no completed physical backups found for %q", restoreDatabase)
	}
	if restoreTargetTime != "" {
		target, err := parseTargetTime(restoreTargetTime, time.Now())
		if err != nil {
			return nil, err
		}
		for _, v := range items {
			if !v.CompletedAt.After(target) {
				return v, nil
			}
		}
		return nil, fmt.Errorf("no physical base backup exists at or before %s", target.Format(time.RFC3339))
	}
	return items[0], nil
}

// parseTargetTime validates --target-time. A target after now can never be reached: PostgreSQL
// would replay the whole archive and then refuse to start.
func parseTargetTime(value string, now time.Time) (time.Time, error) {
	target, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("--target-time must be ISO 8601/RFC3339, e.g. 2026-10-28T15:30:00Z: %w", err)
	}
	if target.After(now) {
		return time.Time{}, fmt.Errorf("--target-time %s is in the future (now %s); omit it to recover to the latest archived WAL", target.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	return target, nil
}

// postgresTargetTime renders t for recovery_target_time. PostgreSQL parses that setting before
// timezone abbreviations are loaded, so "Z" is rejected; a numeric UTC offset always works.
func postgresTargetTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05.999999") + "+00"
}

func runRestorePlan(cmd *cobra.Command, _ []string) error {
	m, err := selectRestoreBackup()
	if err != nil {
		return err
	}
	if m.Type != catalog.TypePhysical {
		return fmt.Errorf("backup %q is logical; use restore run --backup-id %s --target-database <name>", m.ID, m.ID)
	}
	plan, err := buildRecoveryPlan(cmd, m)
	if plan != nil && plan.cleanup != nil {
		defer plan.cleanup()
	}
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Recovery plan for backup %s (%s)\n", m.ID, displayStorage(m.Storage))
	fmt.Fprintf(out, "Recovery target: %s\n", plan.targetDescription())
	if !plan.window.lower.IsZero() {
		upper := "latest archived WAL"
		if !plan.window.upper.IsZero() {
			upper = plan.window.upper.Format(time.RFC3339)
		}
		fmt.Fprintf(out, "Recovery window: %s .. %s\n", plan.window.lower.Format(time.RFC3339), upper)
	}
	fmt.Fprintln(out, plan.report.String())
	if !plan.report.OK {
		return fmt.Errorf("recovery preflight found problems; 'restore run' would be blocked (use --force to override)")
	}
	fmt.Fprintln(out, "Preflight passed. Run 'acrynite restore run ...' with the same selection to recover.")
	return nil
}

func runRestoreRun(cmd *cobra.Command, _ []string) error {
	// Same selection as 'restore plan', so a previewed plan runs against the same backup.
	m, err := selectRestoreBackup()
	if err != nil {
		return err
	}
	if m.Status != catalog.StatusCompleted {
		return fmt.Errorf("backup %q is not completed and cannot be restored", m.ID)
	}
	if restoreBackupID == "" {
		reason := "the newest completed physical backup"
		if restoreTargetTime != "" {
			reason = "the newest backup that finished at or before " + restoreTargetTime
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Selected backup %s (completed %s): %s\n", m.ID, m.CompletedAt.Format(time.RFC3339), reason)
	}
	if m.Type == catalog.TypeLogical {
		return runLogicalRestore(cmd, m)
	}
	return runPhysicalRestore(cmd, m)
}

func runLogicalRestore(cmd *cobra.Command, m *catalog.Manifest) error {
	if restoreTargetDatabase == "" {
		return fmt.Errorf("logical restore requires --target-database")
	}
	if restoreTargetDatabase == m.Database {
		return fmt.Errorf("refusing to restore a logical backup into its source database without an explicit destructive workflow")
	}
	if err := gateRestoreVerify(cmd, m); err != nil {
		return err
	}
	startedAt := time.Now()
	file, cleanup, err := materializeArtifact(m)
	if err != nil {
		return err
	}
	defer cleanup()
	if err = restore.PerformRestore(restoreTargetDatabase, file, restore.RestoreOptions{DatabaseName: restoreTargetDatabase, FilePath: file}); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Logical backup %s restored into %s\n", m.ID, restoreTargetDatabase)
	report := newRecoveryReport(m, startedAt)
	report.Target.Mode = "logical"
	report.Verification.Note = "logical dump restored into " + restoreTargetDatabase
	report.OK = true
	report.finalize(startedAt)
	return emitRecoveryReport(cmd, report)
}

func runPhysicalRestore(cmd *cobra.Command, m *catalog.Manifest) error {
	startedAt := time.Now()
	plan, err := buildRecoveryPlan(cmd, m)
	if err != nil {
		if plan != nil && plan.cleanup != nil {
			plan.cleanup()
		}
		return err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintln(out, plan.report.String())
	if !plan.report.OK {
		if !restoreForce {
			plan.cleanup()
			return fmt.Errorf("recovery preflight failed; fix the problems above or re-run with --force")
		}
		fmt.Fprintln(out, "Proceeding despite preflight failures (--force).")
	}

	if err := configureRecovery(plan.dataDir, plan.recoveryTarget, plan.hasWAL); err != nil {
		plan.cleanup()
		return err
	}

	container := restoreContainerName
	if container == "" {
		container = "acrynite-" + strings.ReplaceAll(m.ID, "_", "-")
	}
	if err := removeStaleContainer(container); err != nil {
		plan.cleanup()
		return err
	}

	pgData := pgDataPath(m.PostgresVersion)
	args := []string{"run", "-d", "--name", container, "--label", recoveryLabel + "=" + m.ID, "-e", "PGDATA=" + pgData, "-v", plan.dataDir + ":" + pgData}
	if plan.hasWAL {
		args = append(args, "-v", plan.walDir+":"+walArchiveMount+":ro")
	}
	if err := prepareRecoveryOwnership(plan.dataDir, &args); err != nil {
		plan.cleanup()
		return err
	}
	if restorePublishPort != "" {
		port, err := strconv.Atoi(restorePublishPort)
		if err != nil || port < 1 || port > 65535 {
			plan.cleanup()
			return fmt.Errorf("--publish-port must be between 1 and 65535")
		}
		args = append(args, "-p", "127.0.0.1:"+restorePublishPort+":5432")
	}
	args = append(args, postgresImage(m.PostgresVersion))

	if output, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		return failRecovery(cmd, plan, container, fmt.Errorf("start recovery container: %w: %s", err, strings.TrimSpace(string(output))))
	}

	pitr := plan.recoveryTarget != ""
	verification, err := verifyRecovery(container, pitr, plan.hasWAL)
	report := newRecoveryReport(m, startedAt)
	plan.fillReport(report)
	report.Container = container
	report.DataDir = plan.recoveryRoot
	report.Verification = verification
	if err != nil {
		report.Verification.Note = err.Error()
		report.finalize(startedAt)
		_ = emitRecoveryReport(cmd, report)
		return failRecovery(cmd, plan, container, err)
	}
	// Success is only declared once PostgreSQL is ready, has left recovery, and (for a
	// point-in-time recovery) actually reached the requested target.
	report.OK = verification.Ready && verification.OutOfRecovery && (!pitr || verification.ReachedTarget)
	report.finalize(startedAt)
	if err := emitRecoveryReport(cmd, report); err != nil {
		return failRecovery(cmd, plan, container, err)
	}
	if !report.OK {
		return failRecovery(cmd, plan, container, fmt.Errorf("recovery did not reach the requested state: %s", verification.Note))
	}
	fmt.Fprintf(out, "Recovery container %q is ready. Recovery data: %s\n", container, plan.recoveryRoot)
	return nil
}

// recoveryPlan holds the staged, validated inputs for a physical recovery: everything
// 'restore plan' inspects and 'restore run' then acts on without re-extracting.
type recoveryPlan struct {
	manifest       *catalog.Manifest
	recoveryRoot   string
	dataDir        string
	walDir         string
	hasWAL         bool
	recoveryTarget string // postgres recovery_target_time value; "" = latest / base-only
	startSegment   string
	timelines      []string
	window         struct{ lower, upper time.Time }
	report         *preflightReport
	cleanup        func()
}

func (p *recoveryPlan) targetDescription() string {
	switch {
	case !p.hasWAL:
		return "base backup state only (no WAL, no point-in-time recovery)"
	case p.recoveryTarget != "":
		return "point-in-time: " + restoreTargetTime
	default:
		return "latest available WAL"
	}
}

// preflightReport collects the recovery preflight checks as ok/fail lines.
type preflightReport struct {
	Checks []verifyCheck `json:"checks"`
	OK     bool          `json:"ok"`
}

func (r *preflightReport) add(name string, ok bool, detail string) {
	if !ok {
		r.OK = false
	}
	r.Checks = append(r.Checks, verifyCheck{Name: name, OK: ok, Detail: detail})
}

func (r *preflightReport) String() string {
	var b strings.Builder
	status := "PASSED"
	if !r.OK {
		status = "FAILED"
	}
	fmt.Fprintf(&b, "Recovery preflight — %s\n", status)
	for _, c := range r.Checks {
		mark := "ok  "
		if !c.OK {
			mark = "FAIL"
		}
		fmt.Fprintf(&b, "  [%s] %s", mark, c.Name)
		if c.Detail != "" {
			fmt.Fprintf(&b, ": %s", c.Detail)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// buildRecoveryPlan runs the full recovery preflight for a physical backup: it stages
// the base backup and WAL archive and validates availability, integrity, storage,
// PostgreSQL compatibility, WAL continuity, timeline history, the recovery target and
// destination disk space. It returns the plan (always, so the caller can clean up) and
// a non-nil error only for usage mistakes; check failures live in plan.report.
func buildRecoveryPlan(cmd *cobra.Command, m *catalog.Manifest) (*recoveryPlan, error) {
	if restoreTarget != "docker" {
		return nil, fmt.Errorf("physical restore requires --target docker")
	}
	if restoreLatest && restoreTargetTime != "" {
		return nil, fmt.Errorf("--latest and --target-time are mutually exclusive")
	}
	hasWAL := m.WALStorage != nil
	if !hasWAL && restoreTargetTime != "" {
		return nil, fmt.Errorf("physical backup %q has no WAL destination; point-in-time recovery (--target-time) is unavailable, restore without it to recover the base backup state", m.ID)
	}

	plan := &recoveryPlan{manifest: m, hasWAL: hasWAL, report: &preflightReport{OK: true}, cleanup: func() {}}
	r := plan.report
	plan.window.lower = m.CompletedAt

	r.add("backup availability", true, fmt.Sprintf("%s, status %s", m.ID, m.Status))

	if restoreSkipVerify {
		r.add("backup integrity", true, "skipped (--skip-verify)")
	} else {
		vr := verifyBackup(m, verifyOptions{wal: false})
		r.add("backup integrity", vr.OK, integritySummary(vr))
	}

	if _, err := exec.LookPath("docker"); err != nil {
		r.add("docker available", false, err.Error())
	} else {
		r.add("docker available", true, "")
	}

	// Stage the artifact and extract it: this exercises storage connectivity.
	archive, artifactCleanup, err := materializeArtifact(m)
	if err != nil {
		r.add("storage connectivity", false, err.Error())
		return plan, nil
	}
	defer artifactCleanup() // the downloaded artifact is only needed until extraction
	recoveryRoot, err := os.MkdirTemp("", "acrynite-recovery-"+m.ID+"-")
	if err != nil {
		return plan, err
	}
	plan.recoveryRoot = recoveryRoot
	plan.cleanup = func() { _ = os.RemoveAll(recoveryRoot) }
	plan.dataDir = filepath.Join(recoveryRoot, "data")
	if err := extractBaseBackup(archive, plan.dataDir); err != nil {
		r.add("storage connectivity", false, err.Error())
		return plan, nil
	}
	r.add("storage connectivity", true, displayStorage(m.Storage))

	checkPostgresCompatibility(r, plan.dataDir, m)

	if hasWAL {
		walDir, err := prepareWALArchive(*m.WALStorage, recoveryRoot)
		if err != nil {
			r.add("WAL availability", false, err.Error())
		} else {
			plan.walDir = walDir
			checkWALPreflight(r, plan)
		}
	} else {
		if err := validateBundledWAL(plan.dataDir); err != nil {
			r.add("WAL availability", false, err.Error())
		} else {
			r.add("WAL availability", true, "base backup bundles the WAL needed to reach consistency (base-only)")
		}
	}

	checkRecoveryTarget(r, plan, m)
	checkDiskSpace(r, plan, m)
	return plan, nil
}

// checkPostgresCompatibility confirms the extracted data directory's catalog version
// matches the manifest and is a version Acrynite's recovery mechanism supports.
func checkPostgresCompatibility(r *preflightReport, dataDir string, m *catalog.Manifest) {
	raw, err := os.ReadFile(filepath.Join(dataDir, "PG_VERSION"))
	if err != nil {
		r.add("PostgreSQL compatibility", false, "cannot read PG_VERSION from the base backup: "+err.Error())
		return
	}
	dataMajor, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		r.add("PostgreSQL compatibility", false, "unreadable PG_VERSION: "+strings.TrimSpace(string(raw)))
		return
	}
	if dataMajor < 12 {
		r.add("PostgreSQL compatibility", false, fmt.Sprintf("PostgreSQL %d is not supported (recovery needs 12 or newer)", dataMajor))
		return
	}
	if mj := postgresMajor(m.PostgresVersion); mj != 0 && mj != dataMajor {
		r.add("PostgreSQL compatibility", false, fmt.Sprintf("data directory is PostgreSQL %d but the manifest records %d", dataMajor, mj))
		return
	}
	r.add("PostgreSQL compatibility", true, fmt.Sprintf("PostgreSQL %d; recovery image postgres:%d", dataMajor, dataMajor))
}

// checkWALPreflight validates WAL availability, continuity and timeline history.
func checkWALPreflight(r *preflightReport, plan *recoveryPlan) {
	present := listWALSegments(plan.walDir)
	if len(present) == 0 {
		r.add("WAL availability", false, "no archived WAL segments found")
		return
	}
	r.add("WAL availability", true, fmt.Sprintf("%d segment(s) at %s", len(present), displayStorage(*plan.manifest.WALStorage)))

	start, err := backupStartSegment(plan.dataDir)
	if err != nil {
		r.add("WAL continuity", false, err.Error())
	} else {
		plan.startSegment = start
		missing, cerr := wal.ValidateContinuity(present, start, "")
		switch {
		case cerr != nil:
			r.add("WAL continuity", false, cerr.Error())
		case len(missing) > 0:
			r.add("WAL continuity", false, fmt.Sprintf("missing %d segment(s): %s", len(missing), summarizeSegments(missing)))
		default:
			r.add("WAL continuity", true, fmt.Sprintf("no gaps from %s to the end of the archive", start))
		}
	}

	for _, t := range wal.TimelinesPresent(present) {
		plan.timelines = append(plan.timelines, fmt.Sprintf("%d", t))
	}
	var missingHist []string
	for _, h := range wal.RequiredHistoryFiles(present) {
		if _, err := os.Stat(filepath.Join(plan.walDir, h)); err != nil {
			missingHist = append(missingHist, h)
		}
	}
	if len(missingHist) > 0 {
		r.add("timeline history", false, "missing history file(s): "+strings.Join(missingHist, ", "))
	} else if len(plan.timelines) > 1 {
		r.add("timeline history", true, "all required .history files present (timelines "+strings.Join(plan.timelines, ", ")+")")
	} else {
		r.add("timeline history", true, "single timeline; no history files required")
	}
}

// checkRecoveryTarget validates the requested recovery point against the window.
func checkRecoveryTarget(r *preflightReport, plan *recoveryPlan, m *catalog.Manifest) {
	if plan.hasWAL && plan.walDir != "" {
		plan.window.upper = latestWALMtime(plan.walDir)
	}
	if restoreTargetTime == "" {
		if plan.hasWAL {
			r.add("recovery target", true, "latest available WAL")
		} else {
			r.add("recovery target", true, "base backup state only")
		}
		return
	}
	target, err := parseTargetTime(restoreTargetTime, time.Now())
	if err != nil {
		r.add("recovery target", false, err.Error())
		return
	}
	plan.recoveryTarget = postgresTargetTime(target)
	if target.Before(m.CompletedAt) {
		r.add("recovery target", false, fmt.Sprintf("predates the base backup (%s)", m.CompletedAt.Format(time.RFC3339)))
		return
	}
	if !plan.window.upper.IsZero() && target.After(plan.window.upper) {
		r.add("recovery target", true, fmt.Sprintf("warning: %s is after the latest archived WAL (~%s); it may not be reachable until more WAL is archived", restoreTargetTime, plan.window.upper.Format(time.RFC3339)))
		return
	}
	r.add("recovery target", true, restoreTargetTime+" is within the recovery window")
}

// checkDiskSpace reports whether the destination volume has room for the recovery.
func checkDiskSpace(r *preflightReport, plan *recoveryPlan, m *catalog.Manifest) {
	// A compressed base backup expands on extraction; estimate conservatively.
	needed := m.SizeBytes * 4
	if plan.walDir != "" {
		needed += utils.DirSize(plan.walDir)
	}
	free, err := utils.FreeDiskBytes(os.TempDir())
	if err != nil {
		r.add("disk space", true, "could not determine free space: "+err.Error())
		return
	}
	detail := fmt.Sprintf("%.1f GB free, ~%.1f GB estimated", float64(free)/1e9, float64(needed)/1e9)
	if needed > 0 && free < uint64(needed) {
		r.add("disk space", false, "insufficient: "+detail)
		return
	}
	r.add("disk space", true, detail)
}

// listWALSegments returns the WAL segment file names (not .history files) in dir.
func listWALSegments(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && walSegmentName.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// latestWALMtime returns the newest modification time among the WAL segments in dir, as
// a best-effort upper bound on the recovery window.
func latestWALMtime(dir string) time.Time {
	var latest time.Time
	for _, name := range listWALSegments(dir) {
		if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}
	return latest
}

// integritySummary condenses a verifyReport into one line for the preflight.
func integritySummary(vr *verifyReport) string {
	if vr.OK {
		return "checksum, completeness and metadata verified"
	}
	for _, c := range vr.Checks {
		if !c.OK {
			return c.Name + ": " + c.Detail
		}
	}
	return "verification failed"
}

// recoveryVerification records what verifyRecovery observed about the recovered server.
type recoveryVerification struct {
	Ready         bool   `json:"ready"`
	OutOfRecovery bool   `json:"out_of_recovery"`
	ReachedTarget bool   `json:"reached_target"`
	LastReplayLSN string `json:"last_replay_lsn,omitempty"`
	FinalTimeline string `json:"final_timeline,omitempty"`
	Note          string `json:"note,omitempty"`
}

// verifyRecovery waits for the recovery container's PostgreSQL to accept connections,
// then confirms it has left recovery and (for PITR) reached the requested target.
func verifyRecovery(container string, pitr, _ bool) (recoveryVerification, error) {
	deadline := time.Now().Add(90 * time.Second)
	for {
		out, _ := exec.Command("docker", "inspect", "-f", "{{.State.Running}}", container).Output()
		if strings.TrimSpace(string(out)) != "true" {
			logs, _ := exec.Command("docker", "logs", "--tail", "30", container).CombinedOutput()
			return recoveryVerification{}, fmt.Errorf("recovery container %q exited during startup:\n%s%s", container, strings.TrimSpace(string(logs)), recoveryFailureHint(string(logs)))
		}
		if res, err := dockerExecPSQL(container, "SELECT 1"); err == nil && res == "1" {
			break
		}
		if time.Now().After(deadline) {
			logs, _ := exec.Command("docker", "logs", "--tail", "30", container).CombinedOutput()
			return recoveryVerification{}, fmt.Errorf("timed out waiting for recovered PostgreSQL to accept connections in %q:\n%s", container, strings.TrimSpace(string(logs)))
		}
		time.Sleep(2 * time.Second)
	}

	v := recoveryVerification{Ready: true}
	if s, err := dockerExecPSQL(container, "SELECT pg_is_in_recovery()"); err == nil {
		v.OutOfRecovery = s == "f"
	}
	if s, err := dockerExecPSQL(container, "SELECT pg_last_wal_replay_lsn()"); err == nil {
		v.LastReplayLSN = s
	}
	if s, err := dockerExecPSQL(container, "SELECT timeline_id FROM pg_control_checkpoint()"); err == nil {
		v.FinalTimeline = s
	}
	logs, _ := exec.Command("docker", "logs", container).CombinedOutput()
	v.ReachedTarget, v.Note = interpretRecoveryState(string(logs), !v.OutOfRecovery, pitr)
	return v, nil
}

// interpretRecoveryState decides, from the container log and recovery state, whether the
// requested recovery target was reached. It is pure so it can be unit-tested.
func interpretRecoveryState(logs string, inRecovery, pitr bool) (bool, string) {
	if strings.Contains(logs, "recovery ended before configured recovery target was reached") {
		return false, "the WAL archive ends before the requested target; recovery could not reach it"
	}
	if inRecovery {
		return false, "PostgreSQL is still in recovery; the target was not reached"
	}
	if pitr {
		if strings.Contains(logs, "recovery stopping") || strings.Contains(logs, "archive recovery complete") {
			return true, "reached the requested recovery target and promoted"
		}
		return true, "recovery completed and the server was promoted"
	}
	return true, "crash recovery reached a consistent state"
}

// dockerExecPSQL runs a single SQL statement inside the recovery container and returns
// the trimmed, tuples-only result.
func dockerExecPSQL(container, sql string) (string, error) {
	out, err := exec.Command("docker", "exec", container, "psql", "-U", "postgres", "-tAc", sql).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// failRecovery cleans up a failed recovery (unless --keep-on-failure) and returns cause.
func failRecovery(cmd *cobra.Command, plan *recoveryPlan, container string, cause error) error {
	if restoreKeepOnFailure {
		fmt.Fprintf(cmd.ErrOrStderr(), "Recovery failed. Container %q and data %s kept for inspection (--keep-on-failure).\n", container, plan.recoveryRoot)
		return cause
	}
	if container != "" {
		_ = exec.Command("docker", "rm", "-f", container).Run()
	}
	if plan != nil && plan.recoveryRoot != "" {
		_ = os.RemoveAll(plan.recoveryRoot)
	}
	return cause
}

// recoveryReport is the end-of-recovery summary, printed and optionally written as JSON.
type recoveryReport struct {
	Backup struct {
		ID                string `json:"id"`
		Type              string `json:"type"`
		Database          string `json:"database"`
		PostgresVersion   string `json:"postgres_version,omitempty"`
		SizeBytes         int64  `json:"size_bytes,omitempty"`
		Checksum          string `json:"checksum,omitempty"`
		ClusterIdentifier string `json:"cluster_identifier,omitempty"`
		Storage           string `json:"storage,omitempty"`
	} `json:"backup"`
	Target struct {
		Mode        string `json:"mode"`
		Requested   string `json:"requested,omitempty"`
		WindowLower string `json:"window_lower,omitempty"`
		WindowUpper string `json:"window_upper,omitempty"`
	} `json:"target"`
	WAL struct {
		Destination  string   `json:"destination,omitempty"`
		StartSegment string   `json:"start_segment,omitempty"`
		Timelines    []string `json:"timelines,omitempty"`
	} `json:"wal"`
	Execution struct {
		StartedAt       string  `json:"started_at"`
		DurationSeconds float64 `json:"duration_seconds"`
	} `json:"execution"`
	Verification recoveryVerification `json:"verification"`
	Container    string               `json:"container,omitempty"`
	DataDir      string               `json:"data_dir,omitempty"`
	OK           bool                 `json:"ok"`
}

func newRecoveryReport(m *catalog.Manifest, startedAt time.Time) *recoveryReport {
	r := &recoveryReport{}
	r.Backup.ID = m.ID
	r.Backup.Type = m.Type
	r.Backup.Database = m.Database
	r.Backup.PostgresVersion = m.PostgresVersion
	r.Backup.SizeBytes = m.SizeBytes
	r.Backup.Checksum = m.Checksum
	r.Backup.ClusterIdentifier = m.ClusterIdentifier
	r.Backup.Storage = displayStorage(m.Storage)
	r.Execution.StartedAt = startedAt.UTC().Format(time.RFC3339)
	return r
}

// fillReport copies the plan's recovery target and WAL details into a report.
func (p *recoveryPlan) fillReport(r *recoveryReport) {
	switch {
	case !p.hasWAL:
		r.Target.Mode = "base-only"
	case p.recoveryTarget != "":
		r.Target.Mode = "timestamp"
		r.Target.Requested = restoreTargetTime
	default:
		r.Target.Mode = "latest"
	}
	if !p.window.lower.IsZero() {
		r.Target.WindowLower = p.window.lower.Format(time.RFC3339)
	}
	if !p.window.upper.IsZero() {
		r.Target.WindowUpper = p.window.upper.Format(time.RFC3339)
	}
	if p.manifest.WALStorage != nil {
		r.WAL.Destination = displayStorage(*p.manifest.WALStorage)
	}
	r.WAL.StartSegment = p.startSegment
	r.WAL.Timelines = p.timelines
}

func (r *recoveryReport) finalize(startedAt time.Time) {
	r.Execution.DurationSeconds = time.Since(startedAt).Seconds()
}

// emitRecoveryReport prints a recovery report and, when --report-file is set, also
// writes it as JSON.
func emitRecoveryReport(cmd *cobra.Command, r *recoveryReport) error {
	out := cmd.OutOrStdout()
	status := "SUCCEEDED"
	if !r.OK {
		status = "FAILED"
	}
	fmt.Fprintf(out, "\nRecovery report — %s\n", status)
	fmt.Fprintf(out, "  Backup:        %s (%s, %s)\n", r.Backup.ID, r.Backup.Type, r.Backup.Database)
	if r.Backup.PostgresVersion != "" {
		fmt.Fprintf(out, "  PG version:    %s\n", r.Backup.PostgresVersion)
	}
	fmt.Fprintf(out, "  Target:        %s", r.Target.Mode)
	if r.Target.Requested != "" {
		fmt.Fprintf(out, " (%s)", r.Target.Requested)
	}
	fmt.Fprintln(out)
	if r.WAL.Destination != "" {
		fmt.Fprintf(out, "  WAL:           %s", r.WAL.Destination)
		if r.WAL.StartSegment != "" {
			fmt.Fprintf(out, ", from %s", r.WAL.StartSegment)
		}
		if len(r.WAL.Timelines) > 0 {
			fmt.Fprintf(out, ", timelines %s", strings.Join(r.WAL.Timelines, ","))
		}
		fmt.Fprintln(out)
	}
	if r.Verification.LastReplayLSN != "" {
		fmt.Fprintf(out, "  Replayed to:   LSN %s (timeline %s)\n", r.Verification.LastReplayLSN, r.Verification.FinalTimeline)
	}
	fmt.Fprintf(out, "  Verification:  ready=%t out-of-recovery=%t reached-target=%t\n", r.Verification.Ready, r.Verification.OutOfRecovery, r.Verification.ReachedTarget)
	if r.Verification.Note != "" {
		fmt.Fprintf(out, "                 %s\n", r.Verification.Note)
	}
	fmt.Fprintf(out, "  Duration:      %.1fs\n", r.Execution.DurationSeconds)

	if restoreReportFile != "" {
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(restoreReportFile, data, 0o644); err != nil {
			return fmt.Errorf("write recovery report: %w", err)
		}
		fmt.Fprintf(out, "  Report:        %s\n", restoreReportFile)
	}
	return nil
}

// prepareRecoveryOwnership makes the restored cluster usable by the postgres user inside the container.
func prepareRecoveryOwnership(dataDir string, args *[]string) error {
	if err := os.Chmod(dataDir, 0o700); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	uid, gid := os.Getuid(), os.Getgid()
	if uid == 0 {
		uid, gid = 999, 999
		err := filepath.Walk(dataDir, func(p string, _ os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			return os.Lchown(p, uid, gid)
		})
		if err != nil {
			return fmt.Errorf("set recovery data ownership: %w", err)
		}
	}
	// Insert --user right after "run" so it precedes the image name.
	a := *args
	*args = append([]string{a[0], "--user", fmt.Sprintf("%d:%d", uid, gid)}, a[1:]...)
	return nil
}

var lastReplayedCommit = regexp.MustCompile(`last completed transaction was at log time (\S+ \S+)`)

// recoveryFailureHint explains well-known PostgreSQL recovery failures found in the container log.
func recoveryFailureHint(logs string) string {
	if !strings.Contains(logs, "recovery ended before configured recovery target was reached") {
		return ""
	}
	last := "an earlier time"
	if m := lastReplayedCommit.FindStringSubmatch(logs); m != nil {
		last = m[1]
	}
	return "\n\nThe WAL archive ends before the requested --target-time: its last transaction was committed at " + last + ".\n" +
		"PostgreSQL stops at a target time only after replaying a transaction committed later than it, and none is archived yet. Either:\n" +
		"  - archive newer WAL: on the source run \"SELECT pg_current_xact_id();\" (needed if the database has been idle since the target) and then\n" +
		"    \"SELECT pg_switch_wal();\", wait for 'acrynite wal status' to advance, and retry;\n" +
		"  - choose a --target-time at or before " + last + "; or\n" +
		"  - omit --target-time to recover to the latest archived WAL."
}

// tarMemberNames lists the base names of the regular files inside a base-backup
// archive (the outer, uncompressed tar produced by bundleDirectory).
func tarMemberNames(path string) ([]string, error) {
	in, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	tr := tar.NewReader(in)
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read backup archive %s: %w", filepath.Base(path), err)
		}
		if h.Typeflag == tar.TypeReg {
			names = append(names, filepath.Base(h.Name))
		}
	}
	return names, nil
}

// requirePhysicalMembers confirms a physical backup contains the files a restore
// depends on: the cluster data (base.tar.gz) and the WAL streamed with it
// (pg_wal.tar.gz, from pg_basebackup -X stream).
func requirePhysicalMembers(members []string) error {
	has := func(name string) bool {
		for _, m := range members {
			if m == name {
				return true
			}
		}
		return false
	}
	var missing []string
	for _, required := range []string{"base.tar.gz", "pg_wal.tar.gz"} {
		if !has(required) {
			missing = append(missing, required)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("physical backup is incomplete: missing %s", strings.Join(missing, ", "))
	}
	return nil
}

func extractBaseBackup(archivePath, dataDir string) error {
	in, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer in.Close()
	outer := tar.NewReader(in)
	found := false
	for {
		header, err := outer.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read physical backup archive: %w", err)
		}
		if header.Typeflag != tar.TypeReg || (filepath.Base(header.Name) != "base.tar.gz" && filepath.Base(header.Name) != "pg_wal.tar.gz") {
			continue
		}
		// pg_wal.tar holds bare segment files, so it belongs under pg_wal/.
		dest := dataDir
		if filepath.Base(header.Name) == "pg_wal.tar.gz" {
			dest = filepath.Join(dataDir, "pg_wal")
		}
		if err := extractGzipTar(outer, dest); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return fmt.Errorf("physical backup does not contain pg_basebackup tar files")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "PG_VERSION")); err != nil {
		return fmt.Errorf("extracted backup is not a PostgreSQL data directory (PG_VERSION missing): %w", err)
	}
	return nil
}

func extractGzipTar(source io.Reader, destination string) error {
	zr, err := gzip.NewReader(source)
	if err != nil {
		return fmt.Errorf("open PostgreSQL base archive: %w", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		clean := filepath.Clean(h.Name)
		if clean == "." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) || clean == ".." {
			return fmt.Errorf("unsafe path in physical backup: %q", h.Name)
		}
		path := filepath.Join(destination, clean)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, os.FileMode(h.Mode)); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, os.FileMode(h.Mode))
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(out, tr)
			closeErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		}
	}
}

// walArchiveMount is where the WAL archive is mounted inside the recovery container.
const walArchiveMount = "/wal_archive"

// configureRecovery prepares dataDir for one of two modes:
//   - base backup only (hasWAL false): no recovery.signal, so PostgreSQL performs crash recovery
//     from backup_label with the WAL bundled in pg_wal and never asks for a restore_command;
//   - point-in-time recovery: recovery.signal plus a restore_command reading the mounted archive,
//     replaying to targetTime (or the end of the archive) before promoting.
func configureRecovery(dataDir, targetTime string, hasWAL bool) error {
	if err := ensureServerConfigFiles(dataDir); err != nil {
		return err
	}
	for _, signal := range []string{"recovery.signal", "standby.signal"} {
		if err := os.Remove(filepath.Join(dataDir, signal)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	// The backup carries the source server's archive_command; a recovered copy must never
	// push its WAL into the production archive.
	config := "\n# Added by Acrynite restore\narchive_mode = 'off'\n"
	if hasWAL {
		config += "restore_command = 'test -f " + walArchiveMount + "/%f && cp " + walArchiveMount + "/%f %p'\n"
		config += "recovery_target_action = 'promote'\n"
		// Follow the newest timeline so recovery works across a promotion in the source's history.
		config += "recovery_target_timeline = 'latest'\n"
		if targetTime != "" {
			config += "recovery_target_time = '" + strings.ReplaceAll(targetTime, "'", "''") + "'\n"
		}
		if err := os.WriteFile(filepath.Join(dataDir, "recovery.signal"), []byte{}, 0o600); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(filepath.Join(dataDir, "postgresql.auto.conf"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(config)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

var (
	walSegmentName  = regexp.MustCompile(`^[0-9A-F]{24}$`)
	backupLabelFile = regexp.MustCompile(`START WAL LOCATION: \S+ \(file ([0-9A-F]{24})\)`)
)

// backupStartSegment reads the first WAL segment the base backup needs from backup_label.
func backupStartSegment(dataDir string) (string, error) {
	label, err := os.ReadFile(filepath.Join(dataDir, "backup_label"))
	if err != nil {
		return "", fmt.Errorf("physical backup has no readable backup_label: %w", err)
	}
	match := backupLabelFile.FindSubmatch(label)
	if match == nil {
		return "", fmt.Errorf("backup_label does not name a START WAL LOCATION segment")
	}
	return string(match[1]), nil
}

// validateBundledWAL checks that a base-only restore can reach consistency from pg_wal alone.
func validateBundledWAL(dataDir string) error {
	start, err := backupStartSegment(dataDir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dataDir, "pg_wal", start)); err != nil {
		return fmt.Errorf("base backup does not include WAL segment %s in pg_wal and has no WAL destination, so it cannot be recovered: %w", start, err)
	}
	return nil
}

// prepareWALArchive returns a host directory holding the archived WAL, to be mounted read-only
// into the container. Local archives are used in place; S3 archives are downloaded first.
func prepareWALArchive(locator catalog.StorageLocator, recoveryRoot string) (string, error) {
	loc, err := locationFromLocator(locator)
	if err != nil {
		return "", fmt.Errorf("WAL destination %s is unavailable: %w", displayStorage(locator), err)
	}
	if loc.Type == location.TypeLocal {
		dir := filepath.Join(loc.Path, "wal")
		info, err := os.Stat(dir)
		if err != nil {
			return "", fmt.Errorf("local WAL archive %s is unavailable: %w", dir, err)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("local WAL archive %s is not a directory", dir)
		}
		return dir, nil
	}
	loc.Prefix = strings.Trim(loc.Prefix, "/")
	if loc.Prefix != "" {
		loc.Prefix += "/"
	}
	loc.Prefix += "wal"
	dir := filepath.Join(recoveryRoot, "wal_archive")
	if _, err := loc.DownloadPrefix(dir); err != nil {
		return "", fmt.Errorf("download WAL archive from %s: %w", displayStorage(locator), err)
	}
	return dir, nil
}

// validateWALArchive checks that walDir holds archived segments reaching past the start of the
// base backup. When the archive stops before that point a target time can never be reached, so
// it is an error; recovering to the end of the archive only warrants a warning.
func validateWALArchive(dataDir, walDir string, hasTargetTime bool) (string, error) {
	start, err := backupStartSegment(dataDir)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(walDir)
	if err != nil {
		return "", fmt.Errorf("read WAL archive: %w", err)
	}
	latest := ""
	for _, e := range entries {
		// Compare log/segment numbers only; a promoted server continues on a higher timeline.
		if !e.IsDir() && walSegmentName.MatchString(e.Name()) && (latest == "" || e.Name()[8:] > latest[8:]) {
			latest = e.Name()
		}
	}
	if latest == "" {
		return "", fmt.Errorf("no archived WAL segments found; point-in-time recovery is impossible")
	}
	if latest[8:] < start[8:] {
		msg := fmt.Sprintf("archived WAL ends at %s, before the base backup starts at %s", latest, start)
		if hasTargetTime {
			return "", fmt.Errorf("%s; the requested --target-time cannot be reached", msg)
		}
		return msg + "; recovery will stop at the end of the base backup", nil
	}
	// The archive reaches past the base backup; make sure there are no gaps in the
	// sequence in between, which would stall replay partway through.
	present := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && walSegmentName.MatchString(e.Name()) {
			present = append(present, e.Name())
		}
	}
	missing, cerr := wal.ValidateContinuity(present, start, "")
	if cerr != nil {
		return "", fmt.Errorf("validate WAL continuity: %w", cerr)
	}
	if len(missing) > 0 {
		msg := fmt.Sprintf("archived WAL is missing %d segment(s) after the base backup (%s)", len(missing), summarizeSegments(missing))
		if hasTargetTime {
			return "", fmt.Errorf("%s; point-in-time recovery cannot replay across the gap", msg)
		}
		return msg + "; recovery will stop at the gap", nil
	}
	return "", nil
}

// summarizeSegments renders up to five segment names for an error or warning message.
func summarizeSegments(segs []string) string {
	const max = 5
	if len(segs) <= max {
		return strings.Join(segs, ", ")
	}
	return strings.Join(segs[:max], ", ") + fmt.Sprintf(", … and %d more", len(segs)-max)
}

const recoveryLabel = "acrynite.recovery-backup"

// removeStaleContainer removes a previous Acrynite recovery container so the attempt can be repeated.
func removeStaleContainer(name string) error {
	out, err := exec.Command("docker", "inspect", "-f", `{{index .Config.Labels "`+recoveryLabel+`"}}`, name).CombinedOutput()
	if err != nil {
		// Docker versions differ in casing: "No such object" vs "error: no such object".
		if strings.Contains(strings.ToLower(string(out)), "no such") {
			return nil
		}
		return fmt.Errorf("inspect container %q: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(string(out)) == "" {
		return fmt.Errorf("container %q exists and was not created by Acrynite; remove it or use --container-name", name)
	}
	if out, err := exec.Command("docker", "rm", "-f", name).CombinedOutput(); err != nil {
		return fmt.Errorf("remove previous recovery container %q: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func postgresMajor(version string) int {
	for _, field := range strings.Fields(version) {
		if n, err := strconv.Atoi(strings.Split(field, ".")[0]); err == nil {
			return n
		}
	}
	return 0
}

// pgDataPath follows the official image layout: PostgreSQL 18+ keeps data under /var/lib/postgresql/<major>/docker.
func pgDataPath(version string) string {
	if major := postgresMajor(version); major >= 18 {
		return fmt.Sprintf("/var/lib/postgresql/%d/docker", major)
	}
	return "/var/lib/postgresql/data"
}

// ensureServerConfigFiles supplies configs that live outside PGDATA on Debian/Ubuntu and are absent from the backup.
func ensureServerConfigFiles(dataDir string) error {
	files := []struct{ name, content string }{
		{"postgresql.conf", "listen_addresses = '*'\nport = 5432\nmax_connections = 100\n"},
		{"pg_hba.conf", "local all all trust\nhost all all 0.0.0.0/0 scram-sha-256\n"},
		{"pg_ident.conf", ""},
	}
	for _, f := range files {
		path := filepath.Join(dataDir, f.name)
		if _, err := os.Stat(path); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.WriteFile(path, []byte(f.content), 0o600); err != nil {
			return fmt.Errorf("write default %s: %w", f.name, err)
		}
	}
	return nil
}

func postgresImage(version string) string {
	for _, field := range strings.Fields(version) {
		if parts := strings.Split(field, "."); len(parts) > 0 {
			if _, err := strconv.Atoi(parts[0]); err == nil {
				return "postgres:" + parts[0]
			}
		}
	}
	return "postgres:latest"
}

func init() {
	databaseCmd.AddCommand(databaseRegisterCmd, databaseListCmd, databaseShowCmd, databaseTestCmd)
	databaseRegisterCmd.Flags().StringVar(&flowHost, "host", "", "PostgreSQL host")
	databaseRegisterCmd.Flags().IntVar(&flowPort, "port", 5432, "PostgreSQL port")
	databaseRegisterCmd.Flags().StringVar(&flowUser, "username", "", "PostgreSQL username")
	databaseRegisterCmd.Flags().StringVar(&flowDatabase, "database", "", "PostgreSQL database")
	databaseRegisterCmd.Flags().StringVar(&flowPassword, "password", "", "Password (prefer PGPASSWORD or a secret store)")
	databaseRegisterCmd.Flags().StringVar(&flowSSLMode, "ssl-mode", "disable", "PostgreSQL SSL mode")
	databaseRegisterCmd.Flags().StringVar(&flowDumpPath, "dump-path", "", "Path to pg_dump")
	databaseListCmd.Flags().StringVar(&flowFormat, "format", "table", "table or json")
	databaseShowCmd.Flags().StringVar(&flowFormat, "format", "table", "table or json")
	storageCmd.AddCommand(storageRegisterCmd, storageListCmd)
	storageRegisterCmd.Flags().StringVar(&storageProvider, "provider", "", "Storage provider (s3)")
	storageRegisterCmd.Flags().StringVar(&storageBucket, "bucket", "", "S3 bucket")
	storageRegisterCmd.Flags().StringVar(&storagePrefix, "prefix", "", "S3 prefix")
	storageRegisterCmd.Flags().StringVar(&storageRegion, "region", "us-east-1", "S3 region")
	storageRegisterCmd.Flags().StringVar(&storageEndpoint, "endpoint", "", "S3-compatible endpoint")
	storageRegisterCmd.Flags().StringVar(&storageAccessKey, "access-key", "", "S3 access key")
	storageRegisterCmd.Flags().StringVar(&storageSecretKey, "secret-key", "", "S3 secret key")
	storageListCmd.Flags().StringVar(&flowFormat, "format", "table", "table or json")
	backupCmd.AddCommand(backupRunV2Cmd, backupListV2Cmd, backupShowV2Cmd, backupVerifyV2Cmd)
	backupRunV2Cmd.Flags().StringVar(&backupDatabase, "database", "", "Registered source database")
	backupRunV2Cmd.Flags().StringVar(&backupType, "type", "", "physical or logical")
	backupRunV2Cmd.Flags().StringVar(&backupStorage, "storage", "", "Registered S3 storage")
	backupRunV2Cmd.Flags().StringVar(&backupPathV2, "path", "", "Direct local destination")
	backupRunV2Cmd.Flags().StringVar(&backupLabel, "name", "", "Human-readable run label")
	backupListV2Cmd.Flags().StringVar(&backupDatabase, "database", "", "Registered source database")
	backupListV2Cmd.Flags().StringVar(&backupListType, "type", "", "physical or logical")
	backupListV2Cmd.Flags().StringVar(&backupListStorage, "storage", "", "Registered S3 storage")
	backupListV2Cmd.Flags().StringVar(&backupListStatus, "status", "", "completed or failed")
	backupListV2Cmd.Flags().IntVar(&backupLimit, "limit", 0, "Maximum results")
	backupListV2Cmd.Flags().StringVar(&flowFormat, "format", "table", "table or json")
	backupShowV2Cmd.Flags().StringVar(&flowFormat, "format", "json", "table or json")
	backupVerifyV2Cmd.Flags().StringVar(&flowFormat, "format", "table", "table or json")
	backupVerifyV2Cmd.Flags().BoolVar(&backupVerifySkipWAL, "skip-wal", false, "Skip WAL-continuity validation (physical backups)")
	scheduleCmd.AddCommand(scheduleCreateCmd, scheduleListCmd, scheduleDaemonCmd)
	scheduleCreateCmd.Flags().StringVar(&scheduleDatabase, "database", "", "Registered source database")
	scheduleCreateCmd.Flags().StringVar(&scheduleType, "type", "", "physical or logical")
	scheduleCreateCmd.Flags().StringVar(&scheduleInterval, "interval", "", "Interval (for example 24h)")
	scheduleCreateCmd.Flags().StringVar(&scheduleStorage, "storage", "", "Registered S3 storage")
	scheduleCreateCmd.Flags().StringVar(&schedulePath, "path", "", "Direct local destination")
	scheduleListCmd.Flags().StringVar(&scheduleListDatabase, "database", "", "Filter database")
	scheduleListCmd.Flags().StringVar(&scheduleListStatus, "status", "", "enabled or paused")
	scheduleListCmd.Flags().StringVar(&flowFormat, "format", "table", "table or json")
	walCmd.AddCommand(walEnableCmd, walStatusCmd, walPushCmd)
	walEnableCmd.Flags().StringVar(&walStorage, "storage", "", "Registered S3 storage")
	walEnableCmd.Flags().StringVar(&walPath, "path", "", "Local directory for WAL files (must be writable by PostgreSQL)")
	walEnableCmd.Flags().BoolVarP(&walAssumeYes, "yes", "y", false, "Answer yes to every prompt (grant permissions, fix WAL directory ownership, restart PostgreSQL)")
	walPushCmd.Flags().StringVar(&walPushFile, "file", "", "WAL source file")
	walPushCmd.Flags().StringVar(&walPushName, "name", "", "WAL segment name")
	recoveryPointsCmd.AddCommand(recoveryPointsListCmd)
	recoveryPointsListCmd.Flags().StringVar(&recoveryDatabase, "database", "", "Registered source database")
	restoreCmd.AddCommand(restorePlanCmd, restoreRunCmd)
	for _, v := range []*cobra.Command{restorePlanCmd, restoreRunCmd} {
		v.Flags().StringVar(&restoreBackupID, "backup-id", "", "Backup ID")
		v.Flags().StringVar(&restoreDatabase, "database", "", "Source database")
		v.Flags().StringVar(&restoreTarget, "target", "", "Physical target (docker)")
		v.Flags().StringVar(&restoreTargetTime, "target-time", "", "RFC3339 recovery timestamp")
		v.Flags().BoolVar(&restoreLatest, "latest", false, "Recover latest verified state")
		v.Flags().BoolVar(&restoreSkipVerify, "skip-verify", false, "Skip pre-restore integrity and metadata verification")
	}
	restoreRunCmd.Flags().BoolVar(&restoreForce, "force", false, "Proceed even if preflight checks fail")
	restoreRunCmd.Flags().BoolVar(&restoreKeepOnFailure, "keep-on-failure", false, "Keep the container and recovery data if recovery fails")
	restoreRunCmd.Flags().StringVar(&restoreTargetDatabase, "target-database", "", "Registered logical-restore target database")
	restoreRunCmd.Flags().StringVar(&restoreContainerName, "container-name", "", "Recovery container name")
	restoreRunCmd.Flags().StringVar(&restorePublishPort, "publish-port", "", "Local PostgreSQL port")
	restoreRunCmd.Flags().StringVar(&restoreReportFile, "report-file", "", "Also write the recovery report to this path as JSON")
}

func storageLocation(name string) (*location.Config, catalog.StorageLocator, error) {
	m, err := provider.GetConfigManager()
	if err != nil {
		return nil, catalog.StorageLocator{}, err
	}
	p, err := m.Get(name)
	if err != nil {
		return nil, catalog.StorageLocator{}, err
	}
	if p.Type != provider.TypeS3 {
		return nil, catalog.StorageLocator{}, fmt.Errorf("storage %q is not an S3 profile", name)
	}
	prefix := strings.Trim(p.Prefix, "/")
	loc := &location.Config{Name: name, Type: location.TypeS3, Provider: name, Prefix: prefix}
	return loc, catalog.StorageLocator{Profile: name, Provider: "s3", Bucket: p.Bucket, Prefix: prefix}, nil
}
func locationFromLocator(v catalog.StorageLocator) (*location.Config, error) {
	if v.Provider == "local" && v.Artifact != "" {
		return &location.Config{Type: location.TypeLocal, Path: v.Artifact}, nil
	}
	if v.Provider != "s3" || v.Profile == "" {
		return nil, fmt.Errorf("unsupported storage locator %q", v.Provider)
	}
	loc, _, err := storageLocation(v.Profile)
	return loc, err
}
func writeManifest(m *catalog.Manifest, loc *location.Config) error {
	if loc == nil {
		m.Storage.Manifest = m.Storage.Artifact + ".manifest.json"
	} else {
		m.Storage.Manifest = strings.Trim(loc.Prefix, "/")
		if m.Storage.Manifest != "" {
			m.Storage.Manifest += "/"
		}
		m.Storage.Manifest += m.ID + ".manifest.json"
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if loc == nil {
		return os.WriteFile(m.Storage.Manifest, data, 0600)
	}
	dir, err := os.MkdirTemp("", "acrynite-manifest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, m.ID+".manifest.json")
	if err = os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	_, err = loc.UploadBackup(path, m.Database)
	return err
}
func materializeArtifact(m *catalog.Manifest) (string, func(), error) {
	if m.Storage.Provider == "local" {
		return m.Storage.Artifact, func() {}, nil
	}
	loc, err := locationFromLocator(m.Storage)
	if err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp("", "acrynite-restore-")
	if err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, filepath.Base(m.Storage.Artifact))
	out, err := loc.DownloadBackup(location.BackupRef{Identifier: m.Storage.Artifact}, path)
	if err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	return out, func() { _ = os.RemoveAll(dir) }, nil
}

// verifyOptions controls how thorough a backup verification is.
type verifyOptions struct {
	wal bool // also validate WAL continuity for physical backups (downloads the archive)
}

type verifyCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

type verifyReport struct {
	BackupID string        `json:"backup_id"`
	Type     string        `json:"type"`
	Status   string        `json:"status"`
	OK       bool          `json:"ok"`
	Checks   []verifyCheck `json:"checks"`
}

func (r *verifyReport) add(name string, ok bool, detail string) {
	if !ok {
		r.OK = false
	}
	r.Checks = append(r.Checks, verifyCheck{Name: name, OK: ok, Detail: detail})
}

func (r *verifyReport) String() string {
	var b strings.Builder
	status := "VALID"
	if !r.OK {
		status = "INVALID"
	}
	fmt.Fprintf(&b, "Backup %s (%s) — %s\n", r.BackupID, r.Type, status)
	for _, c := range r.Checks {
		mark := "ok  "
		if !c.OK {
			mark = "FAIL"
		}
		fmt.Fprintf(&b, "  [%s] %s", mark, c.Name)
		if c.Detail != "" {
			fmt.Fprintf(&b, ": %s", c.Detail)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// verifyBackup checks that a catalogued backup can be trusted: its metadata is sound,
// the stored artifact exists, matches its recorded size and checksum, contains every
// required file, and (for physical backups, when opts.wal is set) its WAL archive has
// no gaps from the base backup onward. It never mutates the catalog.
func verifyBackup(m *catalog.Manifest, opts verifyOptions) *verifyReport {
	r := &verifyReport{BackupID: m.ID, Type: m.Type, Status: m.Status, OK: true}

	// 1. Metadata — if the record itself is unusable, deeper checks are meaningless.
	if err := m.Validate(); err != nil {
		r.add("metadata", false, err.Error())
		return r
	}
	r.add("metadata", true, "manifest complete; status completed")

	// 2. Integrity and completeness.
	file, cleanup, err := materializeArtifact(m)
	if err != nil {
		r.add("artifact available", false, err.Error())
		return r
	}
	defer cleanup()
	r.add("artifact available", true, displayStorage(m.Storage))

	if info, statErr := os.Stat(file); statErr != nil {
		r.add("size", false, statErr.Error())
	} else if m.SizeBytes > 0 && info.Size() != m.SizeBytes {
		r.add("size", false, fmt.Sprintf("artifact is %d bytes but the manifest records %d", info.Size(), m.SizeBytes))
	} else {
		r.add("size", true, fmt.Sprintf("%d bytes", info.Size()))
	}

	expected := strings.TrimPrefix(m.Checksum, "sha256:")
	if sum, hErr := utils.SHA256File(file); hErr != nil {
		r.add("integrity (sha256)", false, hErr.Error())
	} else if !strings.EqualFold(sum, expected) {
		r.add("integrity (sha256)", false, "checksum mismatch: the artifact has been modified or corrupted since it was created")
	} else {
		r.add("integrity (sha256)", true, "checksum matches")
	}

	if m.Type == catalog.TypePhysical {
		if members, mErr := tarMemberNames(file); mErr != nil {
			r.add("completeness", false, mErr.Error())
		} else if cErr := requirePhysicalMembers(members); cErr != nil {
			r.add("completeness", false, cErr.Error())
		} else {
			r.add("completeness", true, "base.tar.gz and pg_wal.tar.gz present")
		}
	} else {
		if res, vErr := restore.ValidateBackupFile(file, ""); vErr != nil {
			r.add("completeness", false, vErr.Error())
		} else if !res.IsValid {
			r.add("completeness", false, strings.Join(res.Errors, "; "))
		} else {
			r.add("completeness", true, fmt.Sprintf("%s dump, %d statement(s)", res.DetectedType, res.StatementCount))
		}
	}

	// 3. WAL continuity (physical only).
	if opts.wal && m.Type == catalog.TypePhysical {
		verifyWALContinuity(r, m)
	}
	return r
}

// gateRestoreVerify runs the pre-restore verification gate: metadata + integrity and
// completeness (WAL continuity is validated inline during a physical restore, so it is
// not re-downloaded here). It is bypassed by --skip-verify.
func gateRestoreVerify(cmd *cobra.Command, m *catalog.Manifest) error {
	if restoreSkipVerify {
		fmt.Fprintln(cmd.OutOrStdout(), "Skipping pre-restore verification (--skip-verify).")
		return nil
	}
	report := verifyBackup(m, verifyOptions{wal: false})
	if !report.OK {
		fmt.Fprintln(cmd.ErrOrStderr(), report.String())
		return fmt.Errorf("backup %s failed verification; fix the backup or re-run with --skip-verify to override", m.ID)
	}
	return nil
}

// verifyWALContinuity adds the WAL-continuity check to a report for a physical backup.
func verifyWALContinuity(r *verifyReport, m *catalog.Manifest) {
	if m.WALStorage == nil {
		r.add("wal continuity", true, "no WAL destination recorded (base-backup state only)")
		return
	}
	start, err := manifestStartSegment(m)
	if err != nil {
		r.add("wal continuity", false, err.Error())
		return
	}
	tmp, err := os.MkdirTemp("", "acrynite-verify-wal-")
	if err != nil {
		r.add("wal continuity", false, err.Error())
		return
	}
	defer os.RemoveAll(tmp)
	walDir, err := prepareWALArchive(*m.WALStorage, tmp)
	if err != nil {
		r.add("wal continuity", false, err.Error())
		return
	}
	entries, err := os.ReadDir(walDir)
	if err != nil {
		r.add("wal continuity", false, fmt.Errorf("read WAL archive: %w", err).Error())
		return
	}
	present := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && walSegmentName.MatchString(e.Name()) {
			present = append(present, e.Name())
		}
	}
	missing, cErr := wal.ValidateContinuity(present, start, "")
	if cErr != nil {
		r.add("wal continuity", false, cErr.Error())
		return
	}
	if len(missing) > 0 {
		r.add("wal continuity", false, fmt.Sprintf("missing %d segment(s) after the base backup: %s", len(missing), summarizeSegments(missing)))
		return
	}
	r.add("wal continuity", true, "no gaps from the base backup to the end of the archive")
}

// manifestStartSegment derives the first WAL segment a physical backup needs from its
// recorded start LSN and timeline.
func manifestStartSegment(m *catalog.Manifest) (string, error) {
	if m.StartLSN == "" {
		return "", fmt.Errorf("manifest has no recorded start LSN; WAL continuity cannot be checked (re-run the backup to record it)")
	}
	tli := 1
	if m.Timeline != "" {
		if n, err := strconv.Atoi(m.Timeline); err == nil && n > 0 {
			tli = n
		}
	}
	return wal.SegmentFromLSN(m.StartLSN, uint32(tli))
}

func backupID() string {
	b := make([]byte, 2)
	if _, err := rand.Read(b); err != nil {
		b = []byte{0, 0}
	}
	return "bkp_" + time.Now().UTC().Format("20060102_150405") + "_" + hex.EncodeToString(b)
}
func displayStorage(v catalog.StorageLocator) string {
	if v.Provider == "local" {
		return v.Artifact
	}
	return fmt.Sprintf("s3://%s/%s", v.Bucket, strings.Trim(v.Prefix, "/"))
}
func databaseStatus(ok bool) string {
	if ok {
		return "active"
	}
	return "not tested"
}

// buildDatabaseArchiveCommand builds an archive_command that needs no knowledge of the server's
// data directory: PostgreSQL runs it from the data directory with %p relative to it, so the
// command captures that directory before changing into workingDir.
func buildDatabaseArchiveCommand(executable, workingDir, databaseName string) string {
	if strings.HasSuffix(strings.ToLower(executable), ".exe") {
		q := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }
		// cmd.exe expands %CD% when the line is parsed, before "cd /d" runs; %% is PostgreSQL's escape for %.
		return fmt.Sprintf("cd /d %s && %s wal push %s --file %s --name %s", q(workingDir), q(executable), q(databaseName), q(`%%CD%%\%p`), q("%f"))
	}
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'" }
	return fmt.Sprintf(`ACRYNITE_PGDATA="$PWD" && cd %s && %s wal push %s --file "$ACRYNITE_PGDATA/%%p" --name %s`, q(workingDir), q(executable), q(databaseName), q("%f"))
}
