/*
 *    Copyright 2023 InfAI (CC SES)
 *
 *    Licensed under the Apache License, Version 2.0 (the "License");
 *    you may not use this file except in compliance with the License.
 *    You may obtain a copy of the License at
 *
 *        http://www.apache.org/licenses/LICENSE-2.0
 *
 *    Unless required by applicable law or agreed to in writing, software
 *    distributed under the License is distributed on an "AS IS" BASIS,
 *    WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 *    See the License for the specific language governing permissions and
 *    limitations under the License.
 */

package pkg

import (
	"context"
	"errors"
	"github.com/SENERGY-Platform/budget/pkg/api"
	"github.com/SENERGY-Platform/budget/pkg/configuration"
	"github.com/SENERGY-Platform/budget/pkg/controller"
	"github.com/SENERGY-Platform/budget/pkg/database"
	"github.com/SENERGY-Platform/budget/pkg/log"
	"github.com/SENERGY-Platform/budget/pkg/metrics"
	"github.com/SENERGY-Platform/budget/pkg/validator"
	"github.com/SENERGY-Platform/go-service-base/struct-logger/attributes"
	"sync"
	"time"
)

// starts services and goroutines; returns a waiting group which is done as soon as all go routines are stopped
func Start(parent context.Context, config configuration.Config, onError func(err error, wg *sync.WaitGroup)) (wg *sync.WaitGroup, err error) {
	wg = &sync.WaitGroup{}
	interval, err := time.ParseDuration(config.ValidationInterval)
	if err != nil {
		return wg, errors.New("invalid validation_interval: " + err.Error())
	}
	if interval <= 0 {
		return wg, errors.New("validation_interval must be positive")
	}

	db, err := database.New(config, parent, wg)
	if err != nil {
		return wg, err
	}

	control := controller.New(config, db)

	v, err := validator.New(config, control)
	if err != nil {
		return wg, err
	}

	err = metrics.Start(parent, wg, config.MetricsPort)
	if err != nil {
		return wg, err
	}

	err = api.Start(parent, wg, config, control)
	if err != nil {
		return wg, err
	}

	wg.Add(1)
	go runValidation(parent, wg, v, interval)
	return wg, nil
}

// runs the budget validation immediately and then every interval until ctx is done; a failed run is logged and the next one still runs
func runValidation(ctx context.Context, wg *sync.WaitGroup, v *validator.Validator, interval time.Duration) {
	defer wg.Done()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		err := v.Run()
		if err != nil {
			log.Logger.Error("budget validation failed", attributes.ErrorKey, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
