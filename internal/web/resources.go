package web

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	gnet "github.com/shirou/gopsutil/v4/net"
)

const resourceSampleInterval = 2 * time.Second

type resourceUsage struct {
	UsedBytes  uint64  `json:"usedBytes"`
	TotalBytes uint64  `json:"totalBytes"`
	Percent    float64 `json:"percent"`
}

type resourceNetwork struct {
	RXBytesPerSec float64 `json:"rxBytesPerSec"`
	TXBytesPerSec float64 `json:"txBytesPerSec"`
	RXTotalBytes  uint64  `json:"rxTotalBytes"`
	TXTotalBytes  uint64  `json:"txTotalBytes"`
}

type resourceSnapshot struct {
	SampledAt  time.Time       `json:"sampledAt"`
	CPUPercent float64         `json:"cpuPercent"`
	Memory     resourceUsage   `json:"memory"`
	Disk       resourceUsage   `json:"disk"`
	Network    resourceNetwork `json:"network"`
}

// resourceSampler keeps a small rolling snapshot of host CPU, memory, disk and
// network usage. Sampling in the background keeps every API request fast and
// gives network rates a previous counter to compare against.
type resourceSampler struct {
	interval time.Duration
	ready    chan struct{}

	mu        sync.RWMutex
	snapshot  resourceSnapshot
	prevNetAt time.Time
	prevNetRX uint64
	prevNetTX uint64
}

func newResourceSampler() *resourceSampler {
	return &resourceSampler{
		interval: resourceSampleInterval,
		ready:    make(chan struct{}),
	}
}

func (s *resourceSampler) start(ctx context.Context) {
	go func() {
		// Prime gopsutil's CPU delta and publish a first snapshot quickly.
		s.refresh(200 * time.Millisecond)
		close(s.ready)

		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.refresh(0)
			}
		}
	}()
}

func (s *resourceSampler) refresh(cpuInterval time.Duration) {
	snap := resourceSnapshot{SampledAt: time.Now().UTC()}

	if percents, err := cpu.Percent(cpuInterval, false); err != nil {
		slog.Warn("reading cpu usage", slog.Any("error", err))
	} else if len(percents) > 0 {
		snap.CPUPercent = roundPercent(clampPercent(percents[0]))
	}

	if vm, err := mem.VirtualMemory(); err != nil {
		slog.Warn("reading memory usage", slog.Any("error", err))
	} else if vm != nil {
		snap.Memory = resourceUsage{
			UsedBytes:  vm.Used,
			TotalBytes: vm.Total,
			Percent:    roundPercent(clampPercent(vm.UsedPercent)),
		}
	}

	if usage, err := disk.Usage("/"); err != nil {
		slog.Warn("reading disk usage", slog.Any("error", err))
	} else if usage != nil {
		snap.Disk = resourceUsage{
			UsedBytes:  usage.Used,
			TotalBytes: usage.Total,
			Percent:    roundPercent(clampPercent(usage.UsedPercent)),
		}
	}

	if rx, tx, err := readNetworkCounters(); err != nil {
		slog.Warn("reading network usage", slog.Any("error", err))
	} else {
		now := time.Now()
		snap.Network = networkRates(s.prevNetRX, s.prevNetTX, rx, tx, now.Sub(s.prevNetAt).Seconds())
		s.prevNetRX, s.prevNetTX, s.prevNetAt = rx, tx, now
	}

	s.mu.Lock()
	s.snapshot = snap
	s.mu.Unlock()
}

// readNetworkCounters sums every interface except loopback, so proxy-to-app
// traffic on loopback does not inflate the host network usage.
func readNetworkCounters() (rx, tx uint64, err error) {
	counters, err := gnet.IOCounters(true)
	if err != nil {
		return 0, 0, err
	}
	for _, counter := range counters {
		if counter.Name == "lo" {
			continue
		}
		rx += counter.BytesRecv
		tx += counter.BytesSent
	}
	return rx, tx, nil
}

func networkRates(prevRX, prevTX, rx, tx uint64, elapsed float64) resourceNetwork {
	out := resourceNetwork{RXTotalBytes: rx, TXTotalBytes: tx}
	if elapsed <= 0 {
		return out
	}
	if rx >= prevRX {
		out.RXBytesPerSec = float64(rx-prevRX) / elapsed
	}
	if tx >= prevTX {
		out.TXBytesPerSec = float64(tx-prevTX) / elapsed
	}
	return out
}

func clampPercent(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return 0
	}
	if value > 100 {
		return 100
	}
	return value
}

func roundPercent(value float64) float64 {
	return math.Round(value*10) / 10
}

func (s *resourceSampler) handle(c *echo.Context) error {
	select {
	case <-s.ready:
	case <-c.Request().Context().Done():
		return c.Request().Context().Err()
	}
	s.mu.RLock()
	snap := s.snapshot
	s.mu.RUnlock()
	return c.JSON(http.StatusOK, snap)
}
