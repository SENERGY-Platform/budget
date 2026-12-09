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

package validator

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/SENERGY-Platform/budget/pkg/configuration"
	"github.com/SENERGY-Platform/budget/pkg/controller"
	"github.com/SENERGY-Platform/budget/pkg/log"
	"github.com/SENERGY-Platform/budget/pkg/metrics"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// testJwt is an unsigned JWT with a subject, which is all jwt.Parse of the token source needs.
const testJwt = "eyJhbGciOiJub25lIn0.eyJzdWIiOiJ1MSJ9."

// keycloakStub answers the token and user endpoints of Keycloak with two users.
func keycloakStub(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/auth/realms/master/protocol/openid-connect/token":
			w.Write([]byte(`{"access_token":"` + testJwt + `","expires_in":300}`))
		case r.URL.Path == "/auth/admin/realms/master/users":
			w.Write([]byte(`[{"id":"u1","username":"alice"},{"id":"u2","username":"bob"}]`))
		case strings.HasSuffix(r.URL.Path, "/role-mappings/realm"):
			w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// stubValidation replaces the registered validations for the test. limits maps a user id to max and actual budget;
// a user id in failing makes the validation return an error.
func stubValidation(t *testing.T, budgetIdentifier string, limits map[string][2]uint64, failing string) {
	orig := validations
	t.Cleanup(func() { validations = orig })
	validations = []func(controller *controller.Controller, token string, userid string, roles []string, adminToken string) (string, uint64, uint64, error){
		func(_ *controller.Controller, _ string, userid string, _ []string, _ string) (string, uint64, uint64, error) {
			if userid == failing {
				return budgetIdentifier, 0, 0, errors.New("lookup failed")
			}
			l := limits[userid]
			return budgetIdentifier, l[0], l[1], nil
		},
	}
}

func newTestValidator(t *testing.T, srv *httptest.Server) *Validator {
	log.InitForTest()
	v, err := New(&configuration.ConfigStruct{KeycloakUrl: srv.URL, KeycloakClientId: "budget", KeycloakClientSecret: "secret"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRunCountsUsersOverLimit(t *testing.T) {
	const budget = "test-counts"
	srv := keycloakStub(t)
	stubValidation(t, budget, map[string][2]uint64{
		"u1": {3, 5}, // over limit
		"u2": {3, 1}, // within limit
	}, "")
	v := newTestValidator(t, srv)

	if err := v.Run(); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(metrics.UsersOverLimit.WithLabelValues(budget)); got != 1 {
		t.Errorf("users over limit: got %v, want 1", got)
	}
	if got := testutil.ToFloat64(metrics.ValidationLastSuccess); got <= 0 {
		t.Errorf("last success timestamp not set: %v", got)
	}
}

func TestRunAbortedKeepsLastCompleteValues(t *testing.T) {
	const budget = "test-abort"
	srv := keycloakStub(t)
	v := newTestValidator(t, srv)

	// First run completes with both users over limit.
	stubValidation(t, budget, map[string][2]uint64{
		"u1": {3, 5},
		"u2": {3, 5},
	}, "")
	if err := v.Run(); err != nil {
		t.Fatal(err)
	}
	wantTimestamp := testutil.ToFloat64(metrics.ValidationLastSuccess)

	// Second run: u1 is over limit, u2 fails, so the run aborts and must not change the gauges.
	stubValidation(t, budget, map[string][2]uint64{
		"u1": {3, 5},
	}, "u2")
	if err := v.Run(); err == nil {
		t.Fatal("expected the run to fail")
	}
	if got := testutil.ToFloat64(metrics.UsersOverLimit.WithLabelValues(budget)); got != 2 {
		t.Errorf("users over limit after aborted run: got %v, want 2", got)
	}
	if got := testutil.ToFloat64(metrics.ValidationLastSuccess); got != wantTimestamp {
		t.Errorf("timestamp after aborted run: got %v, want %v", got, wantTimestamp)
	}
}

// getAllUsers pages through Keycloak in steps of 1000; every page must end up in the result.
func TestGetAllUsersReadsEveryPage(t *testing.T) {
	const total = 1001
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth/realms/master/protocol/openid-connect/token":
			w.Write([]byte(`{"access_token":"` + testJwt + `","expires_in":300}`))
		case "/auth/admin/realms/master/users":
			first, _ := strconv.Atoi(r.URL.Query().Get("first"))
			max, _ := strconv.Atoi(r.URL.Query().Get("max"))
			users := []KeycloakUser{}
			for i := first; i < total && i < first+max; i++ {
				users = append(users, KeycloakUser{Id: "u" + strconv.Itoa(i)})
			}
			json.NewEncoder(w).Encode(users)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	v := newTestValidator(t, srv)

	users, err := v.getAllUsers()
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != total {
		t.Fatalf("got %d users, want %d", len(users), total)
	}
	if users[total-1].Id != "u1000" {
		t.Errorf("last user: got %q, want u1000", users[total-1].Id)
	}
}

func TestJWTGrantWithAssertionKeys(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPem := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))

	var mux sync.Mutex
	var grants []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/realms/master/protocol/openid-connect/token" {
			http.NotFound(w, r)
			return
		}
		r.ParseForm()
		mux.Lock()
		grants = append(grants, r.PostForm)
		mux.Unlock()
		w.Write([]byte(`{"access_token":"` + testJwt + `","expires_in":300}`))
	}))
	t.Cleanup(srv.Close)

	log.InitForTest()
	v, err := New(&configuration.ConfigStruct{KeycloakUrl: srv.URL, KeycloakClientId: "budget", KeycloakClientSecret: "secret",
		KeycloakAssertionKeys: keyPem}, nil)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := v.tokens.Token("u1"); err != nil {
		t.Fatal(err)
	}
	if len(grants) != 1 {
		t.Fatalf("got %d token requests, want 1", len(grants))
	}
	if got := grants[0].Get("grant_type"); got != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		t.Errorf("grant_type: got %q", got)
	}
	if got := grants[0].Get("client_id"); got != "budget" {
		t.Errorf("client_id: got %q", got)
	}
	assertion := grants[0].Get("assertion")
	parts := strings.Split(assertion, ".")
	if len(parts) != 3 {
		t.Fatalf("assertion is no JWT: %q", assertion)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["iss"] != "https://jwt-grant.invalid/budget" || claims["sub"] != "u1" {
		t.Errorf("unexpected assertion claims %v", claims)
	}
}

func TestNewRejectsInvalidAssertionKeys(t *testing.T) {
	if _, err := New(&configuration.ConfigStruct{KeycloakAssertionKeys: "not a pem"}, nil); err == nil {
		t.Error("expected an error for invalid keys")
	}
	if _, err := New(&configuration.ConfigStruct{}, nil); err != nil {
		t.Errorf("without keys: %v", err)
	}
}
