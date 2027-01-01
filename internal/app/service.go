package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/mukkss/MediaFlow/internal/config"
	"github.com/mukkss/MediaFlow/internal/converter"
	"github.com/mukkss/MediaFlow/internal/logger"
	"github.com/mukkss/MediaFlow/internal/output"
	"github.com/mukkss/MediaFlow/internal/queue"
	"github.com/mukkss/MediaFlow/internal/watcher"
)

// AppService manages the core conversion engine and bridges Go to Svelte frontend.
type AppService struct {
	cfg          *config.Config
	isMonitoring bool
	ctx          context.Context
	cancel       context.CancelFunc
	outMgr       *output.Manager
	q            *queue.Queue
	watcher      *watcher.Watcher
	scanner      *watcher.Scanner
	recentJobs   []*queue.Job
	mu           sync.RWMutex
	onEvent      func(event string, data any)
}

// NewAppService initializes the application bridge service.
func NewAppService(cfg *config.Config) *AppService {
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	return &AppService{
		cfg:        cfg,
		recentJobs: make([]*queue.Job, 0, 50),
	}
}

// SetEventEmitter registers a callback for pushing real-time updates to Wails/Svelte.
func (s *AppService) SetEventEmitter(fn func(event string, data any)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onEvent = fn
}

// IsMonitoring returns whether the folder watcher is active.
func (s *AppService) IsMonitoring() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isMonitoring
}

// Start activates folder monitoring and the conversion worker pool.
func (s *AppService) Start() error {
	s.mu.Lock()
	if s.isMonitoring {
		s.mu.Unlock()
		return nil
	}

	if s.cfg.InputDir == "" {
		s.mu.Unlock()
		return fmt.Errorf("please select an input directory to monitor")
	}

	if _, err := os.Stat(s.cfg.InputDir); os.IsNotExist(err) {
		inputDir := s.cfg.InputDir
		s.mu.Unlock()
		return fmt.Errorf("input directory does not exist: %s", inputDir)
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.ctx, s.cancel = ctx, cancel

	inputDir := s.cfg.InputDir
	effectiveOut := s.cfg.EffectiveOutputDir()
	outMgr := output.NewManager(inputDir, effectiveOut)
	outMgr.CleanStaleTemps()
	s.outMgr = outMgr

	opts := &converter.Options{
		VideoCRF:     s.cfg.VideoCRF,
		VideoPreset:  s.cfg.VideoPreset,
		AudioBitrate: s.cfg.AudioBitrate,
		JPEGQuality:  s.cfg.JPEGQuality,
		FFmpegPath:   s.cfg.FFmpegPath,
		FFprobePath:  s.cfg.FFprobePath,
	}

	q := queue.NewQueue(s.cfg.WorkerCount, outMgr, opts, func(job *queue.Job) {
		s.recordJob(job)
		s.emitEvent("job_update", job)
		s.emitEvent("stats_update", s.GetStats())
	})
	s.q = q
	q.Start(ctx)

	onFile := func(path string) {
		q.Enqueue(ctx, path)
	}

	w, err := watcher.NewWatcher(inputDir, effectiveOut, s.cfg.StabilityIntervalMs, s.cfg.StabilityRequiredChecks, onFile)
	if err != nil {
		s.mu.Unlock()
		cancel()
		q.Stop()
		return fmt.Errorf("failed to start filesystem watcher: %w", err)
	}
	s.watcher = w

	if err := w.Start(ctx); err != nil {
		s.mu.Unlock()
		cancel()
		q.Stop()
		return fmt.Errorf("failed to watch directory: %w", err)
	}

	sc := watcher.NewScanner(inputDir, effectiveOut, s.cfg.ScanIntervalSeconds, onFile)
	s.scanner = sc
	go sc.Start(ctx)

	s.isMonitoring = true
	s.mu.Unlock()

	logger.Get().Info("AppService: Monitoring started", "input", inputDir, "output", effectiveOut)
	s.emitEvent("monitoring_state", true)
	return nil
}

// Stop stops the watcher, scanner, and drains in-flight jobs.
func (s *AppService) Stop() error {
	s.mu.Lock()
	if !s.isMonitoring {
		s.mu.Unlock()
		return nil
	}

	cancel := s.cancel
	q := s.q
	s.isMonitoring = false
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if q != nil {
		q.Stop()
	}

	logger.Get().Info("AppService: Monitoring stopped")
	s.emitEvent("monitoring_state", false)
	return nil
}

// GetConfig returns the active configuration.
func (s *AppService) GetConfig() *config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// UpdateConfig applies and persists new configuration settings.
func (s *AppService) UpdateConfig(newCfg *config.Config) error {
	if newCfg == nil {
		return fmt.Errorf("configuration cannot be nil")
	}

	s.mu.Lock()
	newCfg.Validate()
	s.cfg = newCfg
	s.mu.Unlock()

	if err := newCfg.Save(); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	logger.Get().Info("AppService: Config updated", "input", newCfg.InputDir, "workers", newCfg.WorkerCount)
	return nil
}

func (s *AppService) emitEvent(event string, data any) {
	s.mu.RLock()
	fn := s.onEvent
	s.mu.RUnlock()
	if fn != nil {
		fn(event, data)
	}
}

// GetStats returns current conversion counters.
func (s *AppService) GetStats() queue.Stats {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.q == nil {
		return queue.Stats{}
	}
	return s.q.GetStats()
}

// GetRecentJobs returns up to 50 recent jobs.
func (s *AppService) GetRecentJobs() []*queue.Job {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*queue.Job, len(s.recentJobs))
	copy(out, s.recentJobs)
	return out
}

func (s *AppService) recordJob(job *queue.Job) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Update existing job in list if present
	for i, existing := range s.recentJobs {
		if existing.SourcePath == job.SourcePath {
			s.recentJobs[i] = job
			return
		}
	}

	// Insert newest at beginning
	if len(s.recentJobs) >= 50 {
		s.recentJobs = s.recentJobs[:49]
	}
	s.recentJobs = append([]*queue.Job{job}, s.recentJobs...)
}

// OpenFolder opens a folder in the native file explorer.
func (s *AppService) OpenFolder(path string) error {
	if path == "" {
		s.mu.RLock()
		if s.cfg != nil {
			path = s.cfg.EffectiveOutputDir()
		}
		s.mu.RUnlock()
	}

	if path == "" {
		return fmt.Errorf("no output folder is configured yet")
	}

	if err := os.MkdirAll(path, 0755); err != nil {
		return fmt.Errorf("failed to create folder %s: %w", path, err)
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", filepath.Clean(path))
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}

	return cmd.Start()
}
