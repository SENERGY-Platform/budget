/*
 * Copyright 2026 InfAI (CC SES)
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package metrics

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/SENERGY-Platform/budget/pkg/log"
	"github.com/SENERGY-Platform/go-service-base/struct-logger/attributes"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry is separate from the default registry, so tests can read the metrics without global state.
var Registry = prometheus.NewRegistry()

var (
	// UsersOverLimit holds the number of users over their limit per budget identifier, from the last complete validation run.
	UsersOverLimit = promauto.With(Registry).NewGaugeVec(prometheus.GaugeOpts{
		Name: "budget_users_over_limit",
		Help: "Number of users over their budget limit, from the last complete validation run",
	}, []string{"budget_identifier"})

	// ValidationLastSuccess is the time of the last complete validation run. Before the first run it holds the service
	// start, so an alert on its age measures "no complete run for X" from the start and not from 1970.
	ValidationLastSuccess = promauto.With(Registry).NewGauge(prometheus.GaugeOpts{
		Name: "budget_validation_last_success_timestamp_seconds",
		Help: "Unix time of the last complete budget validation run, or of the service start before the first one",
	})

	// ImportTypeLookupFailures counts import types that could not be read, by reason (not_found, forbidden or error for any other failure).
	ImportTypeLookupFailures = promauto.With(Registry).NewCounterVec(prometheus.CounterOpts{
		Name: "budget_import_type_lookup_failures_total",
		Help: "Import type lookups that failed, by reason: not_found, forbidden or error",
	}, []string{"reason"})
)

func init() {
	Registry.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	// Create the series up front, so that increase() in alert rules sees 0 before the first failure.
	ImportTypeLookupFailures.WithLabelValues("not_found")
	ImportTypeLookupFailures.WithLabelValues("forbidden")
	ImportTypeLookupFailures.WithLabelValues("error")
	ValidationLastSuccess.SetToCurrentTime()
}

// Start serves the metrics on /metrics at the given port. The listener is opened before Start returns,
// so a port conflict is reported as an error. Shutdown follows ctx, as in api.Start.
func Start(ctx context.Context, wg *sync.WaitGroup, port string) error {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(Registry, promhttp.HandlerOpts{}))
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 2 * time.Second}
	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return err
	}
	wg.Add(1)
	go func() {
		log.Logger.Info("listening for metrics", "addr", listener.Addr().String())
		if err := server.Serve(listener); err != http.ErrServerClosed {
			log.Logger.Error("metrics server error", attributes.ErrorKey, err)
			panic(err)
		}
	}()
	go func() {
		<-ctx.Done()
		shutdownErr := server.Shutdown(context.Background())
		if shutdownErr != nil {
			log.Logger.Debug("metrics shutdown", attributes.ErrorKey, shutdownErr)
		} else {
			log.Logger.Debug("metrics shutdown")
		}
		wg.Done()
	}()
	return nil
}
