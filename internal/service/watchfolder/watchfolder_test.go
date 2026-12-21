package watchfolder

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/welovemedia/ffmate/v2/internal/database/model"
	"github.com/welovemedia/ffmate/v2/internal/database/repository"
	"github.com/welovemedia/ffmate/v2/internal/dto"
	"github.com/welovemedia/ffmate/v2/internal/metrics"
	"github.com/welovemedia/ffmate/v2/internal/service"
	clientService "github.com/welovemedia/ffmate/v2/internal/service/client"
	"github.com/welovemedia/ffmate/v2/internal/service/ffmpeg"
	presetService "github.com/welovemedia/ffmate/v2/internal/service/preset"
	settingsSvc "github.com/welovemedia/ffmate/v2/internal/service/settings"
	taskService "github.com/welovemedia/ffmate/v2/internal/service/task"
	"github.com/welovemedia/ffmate/v2/internal/service/telemetry"
	webhookService "github.com/welovemedia/ffmate/v2/internal/service/webhook"
	websocketService "github.com/welovemedia/ffmate/v2/internal/service/websocket"
	"github.com/welovemedia/ffmate/v2/testsuite/testserver"
	"goyave.dev/goyave/v5"
	"goyave.dev/goyave/v5/util/testutil"
)

func prepare(t *testing.T) (*testutil.TestServer, *Service) {
	server := testserver.New(t)
	// setup repositories
	presetRepository := (&repository.Preset{DB: server.DB()}).Setup()
	webhookRepository := (&repository.Webhook{DB: server.DB()}).Setup()
	webhookExecutionRepository := (&repository.WebhookExecution{DB: server.DB()}).Setup()
	watchfolderRepository := (&repository.Watchfolder{DB: server.DB()}).Setup()
	taskRepository := (&repository.Task{DB: server.DB()}).Setup()
	clientRepository := (&repository.Client{DB: server.DB()}).Setup()
	settingsRepository := (&repository.Settings{DB: server.DB()}).Setup()

	// setup and register services
	settingsService := settingsSvc.NewService(settingsRepository)
	telemetrySvc := telemetry.NewService(server.Config(), server.DB())
	ffmpegSvc := ffmpeg.NewService()
	websocketSvc := websocketService.NewService(server.DB())
	webhookSvc := webhookService.NewService(webhookRepository, webhookExecutionRepository, server.Config(), websocketSvc)
	presetSvc := presetService.NewService(presetRepository, webhookSvc, websocketSvc)
	taskSvc := taskService.NewService(taskRepository, presetSvc, webhookSvc, websocketSvc, ffmpegSvc, false)
	watchfolderSvc := NewService(watchfolderRepository, webhookSvc, websocketSvc, taskSvc)
	clientSvc := clientService.NewService(clientRepository, "test-1.0.0", websocketSvc)
	for _, svc := range map[string]goyave.Service{
		service.FFMpeg:      ffmpegSvc,
		service.Telemetry:   telemetrySvc,
		service.Websocket:   websocketSvc,
		service.Webhook:     webhookSvc,
		service.Preset:      presetSvc,
		service.Watchfolder: watchfolderSvc,
		service.Task:        taskSvc,
		service.Settings:    settingsService,
		service.Client:      clientSvc,
	} {
		server.RegisterService(svc)
	}

	return server, watchfolderSvc
}

func TestAddWatchfolderDoesNotCountFailedSave(t *testing.T) {
	server, svc := prepare(t)
	require.NoError(t, server.DB().Migrator().DropTable(&model.Watchfolder{}))
	metrics.WatchfoldersCreated.Inc() // InEpsilon cannot compare against zero
	created := promtest.ToFloat64(metrics.WatchfoldersCreated)

	_, err := svc.Add(&dto.NewWatchfolder{Name: "watchfolder"})
	require.ErrorContains(t, err, "no such table")
	assert.InEpsilon(t, created, promtest.ToFloat64(metrics.WatchfoldersCreated), 1e-9, "a failed save must not count as a created watchfolder")
}

func TestUpdateInternal(t *testing.T) {
	_, svc := prepare(t)
	m := &model.Watchfolder{
		UUID:        uuid.NewString(),
		Name:        "test",
		Description: "test",
	}
	w, err := svc.UpdateInternal(m)
	assert.NoError(t, err, "Successful update watchfolder")
	assert.False(t, w.Suspended, "Suspended should be false by default")

	// Toggle suspended and update again
	w.Suspended = true
	w, err = svc.UpdateInternal(w)
	assert.NoError(t, err, "Successful update watchfolder")
	assert.True(t, w.Suspended, "Suspended should be true after update")
}

func TestFilterOutExtension_Exclude(t *testing.T) {
	s := &Service{}
	wf := &model.Watchfolder{
		Filter: &dto.WatchfolderFilter{
			Extensions: &dto.WatchfolderFilterExtensions{
				Exclude: []string{"mp4"},
			},
		},
	}

	assert.True(t, s.filterOutExtension(wf, "/tmp/video.mp4"), "mp4 should be filtered out by exclude list")
	assert.False(t, s.filterOutExtension(wf, "/tmp/video.mov"), "mov should not be filtered out when only mp4 is excluded")
}

func TestFilterOutExtension_Include(t *testing.T) {
	s := &Service{}
	wf := &model.Watchfolder{
		Filter: &dto.WatchfolderFilter{
			Extensions: &dto.WatchfolderFilterExtensions{
				Include: []string{"mp4"},
			},
		},
	}

	assert.False(t, s.filterOutExtension(wf, "/tmp/video.mp4"), "mp4 should NOT be filtered out when included")
	assert.True(t, s.filterOutExtension(wf, "/tmp/video.mkv"), "mkv should be filtered out when not in include list")
	assert.True(t, s.filterOutExtension(wf, "/tmp/backup_mp4"), "file ending with mp4 without dot separator should be filtered out")
	assert.True(t, s.filterOutExtension(wf, "/tmp/clip.fmp4"), "different extension ending with mp4 should be filtered out")
}

func TestFilterOutExtension_LeadingDotAndCombined(t *testing.T) {
	s := &Service{}

	excludeDot := &model.Watchfolder{
		Filter: &dto.WatchfolderFilter{
			Extensions: &dto.WatchfolderFilterExtensions{
				Exclude: []string{".mp4"},
			},
		},
	}
	assert.True(t, s.filterOutExtension(excludeDot, "/tmp/video.mp4"), "leading dot in exclude list should match .mp4")

	combined := &model.Watchfolder{
		Filter: &dto.WatchfolderFilter{
			Extensions: &dto.WatchfolderFilterExtensions{
				Exclude: []string{"tmp"},
				Include: []string{".mp4", "mkv"},
			},
		},
	}
	assert.True(t, s.filterOutExtension(combined, "/tmp/file.tmp"), "excluded extension should be filtered out")
	assert.False(t, s.filterOutExtension(combined, "/tmp/video.mp4"), "included extension with leading dot should pass")
	assert.False(t, s.filterOutExtension(combined, "/tmp/video.mkv"), "included extension without leading dot should pass")
	assert.True(t, s.filterOutExtension(combined, "/tmp/video.avi"), "extension not in include list should still be filtered out when exclude list is non-empty")
}

type testFileInfo struct {
	name string
	size int64
	dir  bool
}

func (f testFileInfo) Name() string       { return f.name }
func (f testFileInfo) Size() int64        { return f.size }
func (f testFileInfo) Mode() os.FileMode  { return 0 }
func (f testFileInfo) ModTime() time.Time { return time.Now() }
func (f testFileInfo) IsDir() bool        { return f.dir }
func (f testFileInfo) Sys() any           { return nil }

func TestShouldProcessFile_NoGrowthChecks(t *testing.T) {
	s := &Service{}
	var states sync.Map
	info := testFileInfo{name: "a.mp4", size: 123}

	ok := s.shouldProcessFile("/tmp/a.mp4", info, &states, 0)
	assert.True(t, ok, "File should be processed immediately when growthChecks is 0")
}

func TestShouldProcessFile_StableSize(t *testing.T) {
	s := &Service{}
	var states = sync.Map{}
	path := "/tmp/a.mp4"

	// growthChecks=3 -> processed on the third consecutive check with a stable size
	ok1 := s.shouldProcessFile(path, testFileInfo{name: "a.mp4", size: 100}, &states, 3)
	assert.False(t, ok1, "First pass should not process yet")

	ok2 := s.shouldProcessFile(path, testFileInfo{name: "a.mp4", size: 100}, &states, 3)
	assert.False(t, ok2, "Second pass should not process yet")

	ok3 := s.shouldProcessFile(path, testFileInfo{name: "a.mp4", size: 100}, &states, 3)
	assert.True(t, ok3, "Third pass with stable size should process")
}

func TestShouldProcessFile_ChecksMatchGrowthChecks(t *testing.T) {
	s := &Service{}
	for growthChecks := 1; growthChecks <= 5; growthChecks++ {
		var states sync.Map
		processedAt := 0
		for check := 1; check <= 10; check++ {
			if s.shouldProcessFile("/tmp/a.mp4", testFileInfo{name: "a.mp4", size: 100}, &states, growthChecks) {
				processedAt = check
				break
			}
		}
		assert.Equal(t, growthChecks, processedAt, "growthChecks=%d must process on check %d", growthChecks, growthChecks)
	}
}

func TestShouldProcessFile_SizeChangesResetsAttempts(t *testing.T) {
	s := &Service{}
	var states = sync.Map{}
	path := "/tmp/a.mp4"

	ok := s.shouldProcessFile(path, testFileInfo{name: "a.mp4", size: 100}, &states, 3)
	assert.False(t, ok, "First pass should not process yet")

	ok = s.shouldProcessFile(path, testFileInfo{name: "a.mp4", size: 200}, &states, 3)
	assert.False(t, ok, "Size changed: attempts reset, still not ready")

	ok = s.shouldProcessFile(path, testFileInfo{name: "a.mp4", size: 200}, &states, 3)
	assert.False(t, ok, "Second stable check after change should still not be ready with growthChecks=3")
	ok = s.shouldProcessFile(path, testFileInfo{name: "a.mp4", size: 200}, &states, 3)
	assert.True(t, ok, "Third stable check after change should process")
}

func TestCreateTask_CreatesTaskWithMetadata(t *testing.T) {
	server, svc := prepare(t)

	// Prepare a watchfolder and a nested file path
	base := t.TempDir()
	sub := filepath.Join(base, "incoming", "clips")
	requireNoErr := func(err error) {
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	requireNoErr(os.MkdirAll(sub, 0o755))

	wf := &model.Watchfolder{
		UUID: uuid.NewString(),
		Path: base,
		// Keep Preset empty to avoid preset resolution branch in task.Add
		Preset: "",
		Name:   "WF",
	}

	filePath := filepath.Join(sub, "video.mp4")

	// createTask should create a task synchronously
	assert.NoError(t, svc.createTask(filePath, wf))

	// Query created tasks
	taskRepo := &repository.Task{DB: server.DB()}
	tasks, _, err := taskRepo.List(0, 10, dto.All)
	assert.NoError(t, err, "listing tasks should not error")
	if assert.NotNil(t, tasks, "tasks should not be nil") && assert.GreaterOrEqual(t, len(*tasks), 1, "at least one task should exist") {
		created := (*tasks)[0]

		// Validate basic fields
		assert.Equal(t, "video.mp4", created.Name, "task name should be the file base")
		if assert.NotNil(t, created.InputFile, "InputFile should not be nil") {
			assert.Equal(t, filePath, created.InputFile.Raw, "InputFile.Raw should match the provided path")
		}
		// Source should be "watchfolder"
		assert.Equal(t, dto.TaskSource("watchfolder"), created.Source, "task source should be 'watchfolder'")

		// Validate ffmate metadata
		if assert.NotNil(t, created.Metadata, "metadata should not be nil") {
			root := (*created.Metadata)
			fv, ok := root["ffmate"]
			if assert.True(t, ok, "ffmate metadata should exist") {
				ffmateMap, ok := fv.(map[string]any)
				if assert.True(t, ok, "ffmate should be a map") {
					wfv, ok := ffmateMap["watchfolder"]
					if assert.True(t, ok, "watchfolder metadata should exist") {
						wfMap, ok := wfv.(map[string]any)
						if assert.True(t, ok, "watchfolder should be a map") {
							if got, ok := wfMap["uuid"].(string); assert.True(t, ok, "uuid should be string") {
								assert.Equal(t, wf.UUID, got, "watchfolder.uuid should match")
							}
							if got, ok := wfMap["path"].(string); assert.True(t, ok, "path should be string") {
								assert.Equal(t, wf.Path, got, "watchfolder.path should match")
							}
							// Relative path and dir
							rel, err := filepath.Rel(wf.Path, filePath)
							assert.NoError(t, err, "should compute relative path")
							if got, ok := wfMap["relativePath"].(string); assert.True(t, ok, "relativePath should be string") {
								assert.Equal(t, rel, got, "relativePath should match")
							}
							if got, ok := wfMap["relativeDir"].(string); assert.True(t, ok, "relativeDir should be string") {
								assert.Equal(t, filepath.Dir(rel), got, "relativeDir should match")
							}
						}
					}
				}
			}
		}
	}
}

func TestSyncWatchfoldersStartsMissingLoops(t *testing.T) {
	_, svc := prepare(t)

	// simulate a watchfolder created by another cluster instance (no loop on this instance)
	w, err := svc.repository.Save(&model.Watchfolder{UUID: uuid.NewString(), Name: "remote", Interval: 3600, Path: t.TempDir()})
	assert.NoError(t, err)
	_, running := svc.running.Load(w.UUID)
	assert.False(t, running, "no loop before sync")

	svc.syncWatchfolders()
	_, running = svc.running.Load(w.UUID)
	assert.True(t, running, "sync must start a loop for an unknown watchfolder")

	// syncing again must not start a second loop
	svc.syncWatchfolders()
	count := 0
	svc.running.Range(func(_, _ any) bool { count++; return true })
	assert.Equal(t, 1, count)
}

func TestProcessWatchfolderLocksOnlyProcessedFiles(t *testing.T) {
	_, svc := prepare(t)

	newWatchfolder := func(preset string) (*model.Watchfolder, string) {
		dir := t.TempDir()
		file := filepath.Join(dir, "video.mp4")
		assert.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
		wf, err := svc.repository.Save(&model.Watchfolder{UUID: uuid.NewString(), Path: dir, Interval: 1, GrowthChecks: 0, Preset: preset})
		assert.NoError(t, err)
		return wf, file
	}

	// preset does not exist (anymore): task creation fails, file must stay unlocked to be retried
	missing, missingFile := newWatchfolder(uuid.NewString())
	// empty preset: task is created, file must be locked
	ok, okFile := newWatchfolder("")

	svc.startWatchfolder(missing)
	svc.startWatchfolder(ok)
	defer func() {
		_ = svc.repository.Delete(missing)
		_ = svc.repository.Delete(ok)
	}()

	assert.Eventually(t, func() bool {
		_, err := os.Stat(okFile + ".lock")
		return err == nil
	}, 5*time.Second, 100*time.Millisecond, "processed file must be locked")

	_, err := os.Stat(missingFile + ".lock")
	assert.True(t, os.IsNotExist(err), "file whose task could not be created must not be locked")
	assert.Eventually(t, func() bool {
		w, err := svc.repository.First(missing.UUID)
		return err == nil && w != nil && w.Error != ""
	}, 5*time.Second, 100*time.Millisecond, "the failed task creation is shown on the watchfolder")
}

func TestProcessWatchfolderPersistsAndClearsError(t *testing.T) {
	_, svc := prepare(t)

	dir := filepath.Join(t.TempDir(), "not-yet-existing")
	wf, err := svc.repository.Save(&model.Watchfolder{UUID: uuid.NewString(), Path: dir, Interval: 1})
	assert.NoError(t, err)

	svc.startWatchfolder(wf)
	defer func() { _ = svc.repository.Delete(wf) }()

	errorOf := func() string {
		w, err := svc.repository.First(wf.UUID)
		if err != nil || w == nil {
			return ""
		}
		return w.Error
	}

	assert.Eventually(t, func() bool { return errorOf() != "" }, 5*time.Second, 100*time.Millisecond, "scan error must be saved")
	assert.Contains(t, errorOf(), dir)

	assert.NoError(t, os.MkdirAll(dir, 0o755))
	assert.Eventually(t, func() bool { return errorOf() == "" }, 5*time.Second, 100*time.Millisecond, "error must be cleared after a successful scan")
}

func TestProcessWatchfolderUsesUpdatedInterval(t *testing.T) {
	_, svc := prepare(t)

	wf, err := svc.repository.Save(&model.Watchfolder{UUID: uuid.NewString(), Path: t.TempDir(), Interval: 1})
	assert.NoError(t, err)
	svc.startWatchfolder(wf)
	defer func() { _ = svc.repository.Delete(wf) }()

	lastCheck := func() int64 {
		w, _ := svc.repository.First(wf.UUID)
		if w == nil {
			return 0
		}
		return w.LastCheck
	}
	assert.Eventually(t, func() bool { return lastCheck() > 0 }, 5*time.Second, 50*time.Millisecond, "first scan")

	// user update: raise the interval
	w, err := svc.repository.First(wf.UUID)
	assert.NoError(t, err)
	w.Interval = 3600
	_, err = svc.repository.Save(w)
	assert.NoError(t, err)

	// allow at most one more scan that was already scheduled with the old interval
	time.Sleep(1500 * time.Millisecond)
	before := lastCheck()
	time.Sleep(2500 * time.Millisecond)
	assert.Equal(t, before, lastCheck(), "no further scans with the old interval")

	w, err = svc.repository.First(wf.UUID)
	assert.NoError(t, err)
	assert.Equal(t, 3600, w.Interval, "scan results must not overwrite the user update")
}

// a file that can not be locked must not get a task at every scan
func TestProcessWatchfolderReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder the user can not write to")
	}
	server, svc := prepare(t)

	dir := t.TempDir()
	file := filepath.Join(dir, "video.mp4")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	wf, err := svc.repository.Save(&model.Watchfolder{UUID: uuid.NewString(), Path: dir, Interval: 1, GrowthChecks: 0})
	require.NoError(t, err)
	svc.startWatchfolder(wf)
	defer func() { _ = svc.repository.Delete(wf) }()

	errorOf := func() string {
		w, err := svc.repository.First(wf.UUID)
		if err != nil || w == nil {
			return ""
		}
		return w.Error
	}
	assert.Eventually(t, func() bool { return errorOf() != "" }, 5*time.Second, 100*time.Millisecond, "the lock error must be saved")
	assert.Contains(t, errorOf(), "failed to lock "+file)

	// wait for more scans: still no task
	time.Sleep(2500 * time.Millisecond)
	var tasks int64
	require.NoError(t, server.DB().Model(&model.Task{}).Count(&tasks).Error)
	assert.Zero(t, tasks, "no task for a file that can not be locked")

	// once the folder is writable, the file is processed exactly once
	require.NoError(t, os.Chmod(dir, 0o755))
	assert.Eventually(t, func() bool { return errorOf() == "" }, 5*time.Second, 100*time.Millisecond, "the error is cleared")
	time.Sleep(2500 * time.Millisecond)
	require.NoError(t, server.DB().Model(&model.Task{}).Count(&tasks).Error)
	assert.Equal(t, int64(1), tasks)
	_, err = os.Stat(file + ".lock")
	assert.NoError(t, err)
}
