package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type reviewModel struct {
	Provider string   `json:"provider"`
	Account  string   `json:"account"`
	Model    string   `json:"model"`
	Label    string   `json:"label"`
	Option   string   `json:"option,omitempty"`
	Efforts  []string `json:"efforts"`
	Default  string   `json:"default,omitempty"`
	Blocked  string   `json:"blocked,omitempty"`
}

type reviewCatalog struct {
	Providers []struct {
		ProviderInstanceID, DisplayName string
		CanRunChildTask                 bool
		Models                          []struct {
			ID, Label string
			Options   []struct {
				ID      string
				Default any
				Values  []any
			}
		}
	}
}

const (
	missingModel   = "This model or effort is unavailable. Choose another reviewer."
	limitedModel   = "This account is at its limit. Wait for a reset or choose another account."
	missingLimits  = "Account limits are unavailable. Check the account in T3."
	missingCatalog = "Cannot reach T3. Check the reviewer connection."
)

// T3 keys native limit rows by environment and provider instance. Do not
// infer identity from a display name, email, or a different provider account.
func reviewLimits(ctx context.Context) map[string][]string {
	var limits struct {
		Accounts []struct {
			ID     string
			Limits struct {
				Windows []struct {
					ID, Kind, ResetsAt string
					UsedPercent        *float64
				}
			}
		}
	}
	b, err := exec.CommandContext(ctx, "t3", "usage", "limits").Output()
	if err != nil || json.Unmarshal(b, &limits) != nil {
		return nil
	}
	full := map[string][]string{}
	for _, a := range limits.Accounts {
		_, id, ok := strings.Cut(a.ID, ":")
		if !ok {
			continue
		}
		for _, w := range a.Limits.Windows {
			if w.UsedPercent == nil || w.ResetsAt != "" && reviewStamp(w.ResetsAt) <= time.Now().UnixMilli() {
				continue
			}
			if _, ok := full[id]; !ok {
				full[id] = nil
			}
			if *w.UsedPercent >= 100 {
				scope := ""
				if w.Kind == "other" {
					scope = strings.ToLower(w.ID)
				}
				full[id] = append(full[id], scope)
			}
		}
	}
	return full
}

func (v *reviewService) models(ctx context.Context, search string) []reviewModel {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	args := object{}
	if search != "" {
		args["search"] = search
	}
	var catalog reviewCatalog
	if !t3Call(ctx, v.cfg.MCP, v.token, "orchestrator_capabilities", args, &catalog) {
		return nil
	}
	limits := reviewLimits(ctx)
	out := []reviewModel{}
	for _, p := range catalog.Providers {
		if !p.CanRunChildTask || p.ProviderInstanceID == "" {
			continue
		}
		for _, m := range p.Models {
			if m.ID == "" {
				continue
			}
			item := reviewModel{Provider: p.ProviderInstanceID, Account: p.DisplayName, Model: m.ID, Label: m.Label, Efforts: []string{}}
			for _, opt := range m.Options {
				if opt.ID != "reasoningEffort" && opt.ID != "effort" {
					continue
				}
				item.Option = opt.ID
				item.Default, _ = opt.Default.(string)
				for _, value := range opt.Values {
					if s, ok := value.(string); ok {
						item.Efforts = append(item.Efforts, s)
					}
				}
			}
			scopes, ok := limits[item.Provider]
			if !ok {
				item.Blocked = missingLimits
			}
			for _, scope := range scopes {
				if strings.Contains(strings.ToLower(item.Model), scope) {
					item.Blocked = limitedModel
				}
			}
			out = append(out, item)
		}
	}
	return out
}

func (v *reviewService) validate(ctx context.Context, s reviewerSettings) string {
	models := v.models(ctx, s.Model)
	if models == nil {
		return missingCatalog
	}
	for _, m := range models {
		if m.Provider == s.Provider && m.Model == s.Model && (slices.Contains(m.Efforts, s.Effort) || m.Option == "" && s.Effort == "") {
			return m.Blocked
		}
	}
	return missingModel
}

// The local runner uses the same live catalog, option keys and quota check
// as the owner page. No credentials, notes or review state on stdout.
func reviewModelsCommand(args []string) error {
	if len(args) != 1 || os.Getenv("BOXDECK_DEMO") == "1" {
		return errReviewUnavailable
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	cfg, err := loadConfig(configPath(home), home)
	if err != nil {
		return errReviewUnavailable
	}
	v := newReviewService(cfg)
	if !v.cfg.enabled() {
		return errReviewUnavailable
	}
	models := v.models(context.Background(), args[0])
	if models == nil {
		return errReviewUnavailable
	}
	return json.NewEncoder(os.Stdout).Encode(models)
}
