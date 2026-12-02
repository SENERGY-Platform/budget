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

package controller

import (
	"encoding/base64"
	"errors"
	"net/http"
	"testing"

	"github.com/SENERGY-Platform/budget/pkg/log"
	"github.com/SENERGY-Platform/budget/pkg/metrics"
	importrepoapi "github.com/SENERGY-Platform/import-repository/lib/api"
	"github.com/SENERGY-Platform/import-repository/lib/model"
	"github.com/SENERGY-Platform/service-commons/pkg/jwt"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// fakeImportRepo answers every lookup with the given status code, so getImportTypeCost takes its failure branch.
type fakeImportRepo struct {
	importrepoapi.Controller
	code int
}

func (f fakeImportRepo) ReadImportType(id string, token jwt.Token) (model.ImportType, error, int) {
	return model.ImportType{}, errors.New("lookup failed"), f.code
}

// unsignedToken returns a JWT without signature; jwt.Parse does not verify signatures.
func unsignedToken(t *testing.T) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none","typ":"JWT"}`)) + "." + enc([]byte(`{"sub":"user-1"}`)) + "."
}

func TestGetImportTypeCostCountsLookupFailures(t *testing.T) {
	log.InitForTest()
	tests := []struct {
		name   string
		code   int
		reason string
	}{
		{name: "not found", code: http.StatusNotFound, reason: "not_found"},
		{name: "forbidden", code: http.StatusForbidden, reason: "forbidden"},
		{name: "other error", code: http.StatusBadGateway, reason: "error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Controller{importRepo: fakeImportRepo{code: tt.code}}
			counter := metrics.ImportTypeLookupFailures.WithLabelValues(tt.reason)
			before := testutil.ToFloat64(counter)

			cost, err := c.getImportTypeCost("user-1", unsignedToken(t), "import-type-1")
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
			if cost != 0 {
				t.Errorf("expected cost 0, got %d", cost)
			}
			if after := testutil.ToFloat64(counter); after-before != 1 {
				t.Errorf("counter %s: got increase %v, want 1", tt.reason, after-before)
			}
		})
	}
}
