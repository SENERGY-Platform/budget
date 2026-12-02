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

package validator

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/SENERGY-Platform/budget/pkg/configuration"
	"github.com/SENERGY-Platform/budget/pkg/controller"
	"github.com/SENERGY-Platform/budget/pkg/log"
	"github.com/SENERGY-Platform/budget/pkg/metrics"
)

type Validator struct {
	config      configuration.Config
	controller  *controller.Controller
	clientToken *OpenidToken
}

var validations = []func(controller *controller.Controller, token string, userid string, roles []string, adminToken string) (budgetIdentifier string, maxBudget uint64, actualBudget uint64, err error){}

func New(config configuration.Config, controller *controller.Controller) (v *Validator, err error) {
	// No token here: Run fetches one, so the API does not depend on Keycloak at startup.
	v = &Validator{config: config, controller: controller}
	return
}

func (v *Validator) Run() (err error) {
	// The service outlives the client token, so every run starts with a new one.
	err = v.setClientToken()
	if err != nil {
		return err
	}
	users, err := v.getAllUsers()
	if err != nil {
		return err
	}
	overLimit := map[string]float64{}
	for _, user := range users {
		roles, err := v.getUserRoles(user.Id)
		if err != nil {
			return fmt.Errorf("roles of user %s: %w", user.Id, err)
		}
		var token *OpenidToken
		for _, validation := range validations {
			if token == nil || token.Expired() {
				token, err = v.exchangeUserToken(user.Id)
				if err != nil {
					return fmt.Errorf("token exchange for user %s: %w", user.Id, err)
				}
			}
			budgetIdentifier, maxBudget, actualBudget, err := validation(v.controller, "Bearer "+token.AccessToken, user.Id, roles, v.clientToken.AccessToken)
			if err != nil {
				return fmt.Errorf("validation of user %s: %w", user.Id, err)
			}
			if v.config.Debug {
				log.Logger.Debug("budget validation", "username", user.Username, "user_id", user.Id, "budget_identifier", budgetIdentifier, "actual_budget", actualBudget, "max_budget", maxBudget)
			}
			if _, ok := overLimit[budgetIdentifier]; !ok {
				overLimit[budgetIdentifier] = 0
			}
			if actualBudget > maxBudget {
				overLimit[budgetIdentifier]++
				v.notifyOverBudget(budgetIdentifier, user, maxBudget, actualBudget)
			}
		}
	}
	// Gauges change only after a complete run, so an aborted run leaves the last complete values in place.
	metrics.UsersOverLimit.Reset()
	for budgetIdentifier, count := range overLimit {
		metrics.UsersOverLimit.WithLabelValues(budgetIdentifier).Set(count)
	}
	metrics.ValidationLastSuccess.SetToCurrentTime()
	return nil
}

func (v *Validator) setClientToken() (err error) {
	now := time.Now()
	resp, err := http.PostForm(v.config.KeycloakUrl+"/auth/realms/master/protocol/openid-connect/token", url.Values{
		"client_id":     {v.config.KeycloakClientId},
		"client_secret": {v.config.KeycloakClientSecret},
		"grant_type":    {"client_credentials"},
	})
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return handleHttpErr(resp)
	}
	v.clientToken = &OpenidToken{}
	err = json.NewDecoder(resp.Body).Decode(v.clientToken)
	if err != nil {
		return
	}
	v.clientToken.requestTime = now
	return
}

func (v *Validator) exchangeUserToken(userId string) (token *OpenidToken, err error) {
	now := time.Now()
	resp, err := http.PostForm(v.config.KeycloakUrl+"/auth/realms/master/protocol/openid-connect/token", url.Values{
		"client_id":         {v.config.KeycloakClientId},
		"client_secret":     {v.config.KeycloakClientSecret},
		"grant_type":        {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"requested_subject": {userId},
	})
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, handleHttpErr(resp)
	}
	token = &OpenidToken{}
	err = json.NewDecoder(resp.Body).Decode(token)
	if err != nil {
		return
	}
	token.requestTime = now
	return
}

func (v *Validator) getAllUsers() (users []KeycloakUser, err error) {
	limit := 1000
	users = []KeycloakUser{}
	for {
		if v.clientToken == nil || v.clientToken.Expired() {
			err = v.setClientToken()
			if err != nil {
				return
			}
		}

		req, err := http.NewRequest(http.MethodGet, v.config.KeycloakUrl+"/auth/admin/realms/master/users?max="+strconv.Itoa(limit)+"&first="+strconv.Itoa(len(users)), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+v.clientToken.AccessToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, handleHttpErr(resp)
		}
		newUsers := []KeycloakUser{}
		err = json.NewDecoder(resp.Body).Decode(&newUsers)
		if err != nil {
			return nil, err
		}
		users = append(users, newUsers...)
		if len(newUsers) < limit {
			break
		}
	}

	return
}

func (v *Validator) getUserRoles(userId string) (roles []string, err error) {
	if v.clientToken == nil || v.clientToken.Expired() {
		err = v.setClientToken()
		if err != nil {
			return
		}
	}

	req, err := http.NewRequest(http.MethodGet, v.config.KeycloakUrl+"/auth/admin/realms/master/users/"+userId+"/role-mappings/realm", nil)
	req.Header.Set("Authorization", "Bearer "+v.clientToken.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, handleHttpErr(resp)
	}
	roleMappings := []KeycloakRealmRoleMapping{}
	err = json.NewDecoder(resp.Body).Decode(&roleMappings)
	if err != nil {
		return nil, err
	}
	roles = []string{}
	for _, mapping := range roleMappings {
		roles = append(roles, mapping.Name)
	}
	return
}

func (v *Validator) notifyOverBudget(budgetIdentifier string, user KeycloakUser, maxBudget uint64, actualBudget uint64) {
	msg := fmt.Sprintf("ALERT! User %s %s overuses budget %s by %d", user.Username, user.Id, budgetIdentifier, actualBudget-maxBudget)
	log.Logger.Warn(msg, "username", user.Username, "user_id", user.Id, "budget_identifier", budgetIdentifier, "max_budget", maxBudget, "actual_budget", actualBudget)
}

func handleHttpErr(resp *http.Response) error {
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return errors.New(strconv.Itoa(resp.StatusCode) + " " + string(body))
}
