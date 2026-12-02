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
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// Before the first validation run the timestamp holds the service start, so the age-based alert does not fire right after a deploy.
func TestValidationLastSuccessStartsAtServiceStart(t *testing.T) {
	got := testutil.ToFloat64(ValidationLastSuccess)
	if age := float64(time.Now().UnixNano())/1e9 - got; age < 0 || age > 60 {
		t.Errorf("timestamp at start: got %v, age %vs", got, age)
	}
}
