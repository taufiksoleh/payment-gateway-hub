package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
)

// HealthSnapshotter is the part of usecase.ProviderHealth metrics read.
type HealthSnapshotter interface {
	Snapshot(now time.Time) []circuit.Status[usecase.ProviderKey]
}

var providerCircuit = prometheus.NewDesc(namespace+"_provider_circuit_open",
	"1 while routing skips a provider channel after repeated timeouts or 5xx answers.",
	[]string{"provider", "method", "channel"}, nil)

// WatchProviderHealth exports open provider circuits, read on each scrape.
// Channels without recent failures aren't listed.
func (m *Metrics) WatchProviderHealth(h HealthSnapshotter, now func() time.Time) {
	m.registry.MustRegister(&healthCollector{health: h, now: now})
}

type healthCollector struct {
	health HealthSnapshotter
	now    func() time.Time
}

func (c *healthCollector) Describe(ch chan<- *prometheus.Desc) { ch <- providerCircuit }

func (c *healthCollector) Collect(ch chan<- prometheus.Metric) {
	for _, s := range c.health.Snapshot(c.now()) {
		open := 0.0
		if s.State == circuit.Open {
			open = 1
		}
		ch <- prometheus.MustNewConstMetric(providerCircuit, prometheus.GaugeValue, open,
			string(s.Key.Provider), string(s.Key.Method), string(s.Key.Channel))
	}
}
