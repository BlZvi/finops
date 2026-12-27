// Package config handles configuration loading from TOML, YAML, and JSON files.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"

	"github.com/BlZvi/finops-dashboard/internal/connect"
	"github.com/BlZvi/finops-dashboard/internal/fleet"
)

// AIConfig configures `finops ai`.
type AIConfig struct {
	Provider string `toml:"provider" yaml:"provider" json:"provider"` // openai | anthropic | vertex_anthropic | vertex_gemini
	Project  string `toml:"project" yaml:"project" json:"project"`    // GCP project (vertex_*)
	Location string `toml:"location" yaml:"location" json:"location"` // Vertex region, e.g. us-east5 (vertex_*)
	BaseURL  string `toml:"base_url" yaml:"base_url" json:"base_url"`
	Model    string `toml:"model" yaml:"model" json:"model"`
}

// NotifyConfig declares a notification channel; Secret must be env:VAR or file:/path.
type NotifyConfig struct {
	Name    string   `toml:"name" yaml:"name" json:"name"`
	Kind    string   `toml:"kind" yaml:"kind" json:"kind"`
	Secret  string   `toml:"secret" yaml:"secret" json:"secret"`
	Channel string   `toml:"channel" yaml:"channel" json:"channel"`
	URL     string   `toml:"url" yaml:"url" json:"url"`
	Events  []string `toml:"events" yaml:"events" json:"events"`
}

// Config holds all configuration options.
// Can be loaded from TOML, YAML, or JSON files.
type Config struct {
	// Profile/account selection
	Profiles []string `toml:"profiles" yaml:"profiles" json:"profiles"`
	Regions  []string `toml:"regions" yaml:"regions" json:"regions"`
	Combine  bool     `toml:"combine" yaml:"combine" json:"combine"`

	// Filtering
	TimeRange int      `toml:"time_range" yaml:"time_range" json:"time_range"`
	Tags      []string `toml:"tag" yaml:"tag" json:"tag"` // Key=Value format

	// Mode
	Trend bool `toml:"trend" yaml:"trend" json:"trend"`
	Audit bool `toml:"audit" yaml:"audit" json:"audit"`

	// Export
	ReportName string   `toml:"report_name" yaml:"report_name" json:"report_name"`
	ReportType []string `toml:"report_type" yaml:"report_type" json:"report_type"` // csv, json, pdf
	Dir        string   `toml:"dir" yaml:"dir" json:"dir"`

	// S3 export
	S3Bucket  string `toml:"s3_bucket" yaml:"s3_bucket" json:"s3_bucket"`
	S3Prefix  string `toml:"s3_prefix" yaml:"s3_prefix" json:"s3_prefix"`
	S3Profile string `toml:"s3_profile" yaml:"s3_profile" json:"s3_profile"`

	// Slack
	SlackChannel string `toml:"slack" yaml:"slack" json:"slack"`

	// Multi-cloud / Auth
	Cloud    string   `toml:"cloud" yaml:"cloud" json:"cloud"` // aws, azure, gcp
	RoleARNs []string `toml:"role_arns" yaml:"role_arns" json:"role_arns"`

	// Web Identity (for K8s/EKS)
	WebIdentityTokenFile string `toml:"web_identity_token_file" yaml:"web_identity_token_file" json:"web_identity_token_file"`

	// Audit options
	RequiredTags []string `toml:"required_tags" yaml:"required_tags" json:"required_tags"`

	// Azure-specific
	AzureSubscriptionID string `toml:"azure_subscription_id" yaml:"azure_subscription_id" json:"azure_subscription_id"`
	AzureTenantID       string `toml:"azure_tenant_id" yaml:"azure_tenant_id" json:"azure_tenant_id"`

	// GCP-specific
	GCPProjectID string `toml:"gcp_project_id" yaml:"gcp_project_id" json:"gcp_project_id"`

	// Platform (store / collector / rules / AI / notifications)
	Connections         []connect.SpecFile `toml:"connections" yaml:"connections" json:"connections"`
	InventoryRates      []fleet.SKU        `toml:"inventory_rates" yaml:"inventory_rates" json:"inventory_rates"`
	InitialBillingDays  int                `toml:"initial_billing_days" yaml:"initial_billing_days" json:"initial_billing_days"`
	CostTagKeys         []string           `toml:"cost_tag_keys" yaml:"cost_tag_keys" json:"cost_tag_keys"`
	SyncSchedule        string             `toml:"sync_schedule" yaml:"sync_schedule" json:"sync_schedule"`
	SlowSyncInterval    string             `toml:"slow_sync_interval" yaml:"slow_sync_interval" json:"slow_sync_interval"`             // Go duration, default 23h
	CERequestsPerSecond float64            `toml:"ce_requests_per_second" yaml:"ce_requests_per_second" json:"ce_requests_per_second"` // AWS Cost Explorer; 0 = default 5, negative = unlimited
	StaleAfter          string             `toml:"stale_after" yaml:"stale_after" json:"stale_after"`                                  // alert when no successful sync for this long; default 2x sync interval + 15m
	CostMetric          string             `toml:"cost_metric" yaml:"cost_metric" json:"cost_metric"`                                  // amortized (default) | actual
	AI                  AIConfig           `toml:"ai" yaml:"ai" json:"ai"`
	Notify              []NotifyConfig     `toml:"notify" yaml:"notify" json:"notify"`
	SlackBot            SlackBotConfig     `toml:"slack_bot" yaml:"slack_bot" json:"slack_bot"`
	AnomalyMinImpact    float64            `toml:"anomaly_min_impact" yaml:"anomaly_min_impact" json:"anomaly_min_impact"` // smallest daily increase reported by app-side detection; default 100
}

// SlackBotConfig turns on the daily report and, with an app token, answers over Socket Mode.
type SlackBotConfig struct {
	BotToken           string            `toml:"bot_token" yaml:"bot_token" json:"bot_token"`                   // env:VAR or file:/path
	AppToken           string            `toml:"app_token" yaml:"app_token" json:"app_token"`                   // env:VAR or file:/path; empty = report only
	Channel            string            `toml:"channel" yaml:"channel" json:"channel"`                         // channel ID
	ReportSchedule     string            `toml:"report_schedule" yaml:"report_schedule" json:"report_schedule"` // cron, default 0 8 * * *
	TeamID             string            `toml:"team_id" yaml:"team_id" json:"team_id"`
	Owners             map[string]string `toml:"owners" yaml:"owners" json:"owners"`
	OwnerReminders     bool              `toml:"owner_reminders" yaml:"owner_reminders" json:"owner_reminders"`
	ReminderSchedule   string            `toml:"reminder_schedule" yaml:"reminder_schedule" json:"reminder_schedule"`
	ReminderLead       string            `toml:"reminder_lead" yaml:"reminder_lead" json:"reminder_lead"`
	Inventory          string            `toml:"inventory" yaml:"inventory" json:"inventory"`
	Policy             string            `toml:"policy" yaml:"policy" json:"policy"`
	AIQuestions        bool              `toml:"ai_questions" yaml:"ai_questions" json:"ai_questions"`
	AllowAIDataSharing bool              `toml:"allow_ai_data_sharing" yaml:"allow_ai_data_sharing" json:"allow_ai_data_sharing"`
	AIUsers            []string          `toml:"ai_users" yaml:"ai_users" json:"ai_users"`
}

var channelID = regexp.MustCompile(`^[CG][A-Z0-9]{6,}$`)
var slackUserID = regexp.MustCompile(`^[UW][A-Z0-9]{6,}$`)
var slackTeamID = regexp.MustCompile(`^T[A-Z0-9]{6,}$`)

// LoadConfig loads configuration from a file (TOML, YAML, or JSON).
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	ext := strings.ToLower(filepath.Ext(path))
	cfg := &Config{}

	switch ext {
	case ".toml":
		if err := toml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("failed to parse TOML: %w", err)
		}
	case ".yaml", ".yml":
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("failed to parse YAML: %w", err)
		}
	case ".json":
		if err := json.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("failed to parse JSON: %w", err)
		}
	default:
		return nil, fmt.Errorf("unsupported config file format: %s (use .toml, .yaml, .yml, or .json)", ext)
	}

	// Apply defaults
	cfg.ApplyDefaults()

	return cfg, nil
}

// ApplyDefaults sets default values for unset fields.
func (c *Config) ApplyDefaults() {
	if c.Cloud == "" {
		c.Cloud = "aws"
	}
	if len(c.ReportType) == 0 {
		c.ReportType = []string{"csv"}
	}
	if c.Dir == "" {
		c.Dir = "."
	}
	if len(c.CostTagKeys) == 0 {
		c.CostTagKeys = []string{"Environment", "Team", "Owner", "CostCenter"}
	}
	if c.SlowSyncInterval == "" {
		c.SlowSyncInterval = "23h"
	}
	if c.InitialBillingDays == 0 {
		c.InitialBillingDays = 7
	}
	if c.CERequestsPerSecond == 0 {
		c.CERequestsPerSecond = 5
	}
	if c.CostMetric == "" {
		c.CostMetric = "amortized"
	}
	if c.SlackBot.ReportSchedule == "" {
		c.SlackBot.ReportSchedule = "0 8 * * *"
	}
	if c.SlackBot.ReminderSchedule == "" {
		c.SlackBot.ReminderSchedule = "15 * * * *"
	}
	if c.SlackBot.ReminderLead == "" {
		c.SlackBot.ReminderLead = "72h"
	}
	if c.SyncSchedule == "" {
		c.SyncSchedule = "0 */6 * * *"
	}
	if len(c.RequiredTags) == 0 {
		c.RequiredTags = []string{"Name", "Environment", "Owner"}
	}
}

// ParseTags converts []string{"Key=Value"} to map[string]string.
func (c *Config) ParseTags() map[string]string {
	result := make(map[string]string)
	for _, t := range c.Tags {
		parts := strings.SplitN(t, "=", 2)
		if len(parts) == 2 {
			result[parts[0]] = parts[1]
		}
	}
	return result
}

// HasS3Export returns true if S3 export is configured.
func (c *Config) HasS3Export() bool {
	return c.S3Bucket != "" && c.S3Profile != ""
}

// HasSlackExport returns true if Slack export is configured.
func (c *Config) HasSlackExport() bool {
	return c.SlackChannel != ""
}

// Validate checks the configuration for errors.
func (c *Config) Validate() error {
	if c.InitialBillingDays != 0 && (c.InitialBillingDays < 7 || c.InitialBillingDays > 365) {
		return fmt.Errorf("initial_billing_days must be between 7 and 365")
	}
	if c.S3Bucket != "" && c.S3Profile == "" {
		return fmt.Errorf("s3_profile is required when s3_bucket is specified")
	}
	if c.SlowSyncInterval != "" {
		if d, err := time.ParseDuration(c.SlowSyncInterval); err != nil || d < time.Hour {
			return fmt.Errorf("invalid slow_sync_interval %q (a Go duration of at least 1h, e.g. 23h)", c.SlowSyncInterval)
		}
	}
	if c.StaleAfter != "" {
		if d, err := time.ParseDuration(c.StaleAfter); err != nil || d < 10*time.Minute {
			return fmt.Errorf("invalid stale_after %q (a Go duration of at least 10m)", c.StaleAfter)
		}
	}
	if b := c.SlackBot; b.BotToken != "" || b.AppToken != "" || b.Channel != "" || b.OwnerReminders || len(b.Owners) > 0 || b.AIQuestions {
		if b.BotToken == "" {
			return fmt.Errorf("slack_bot.bot_token is required")
		}
		if !channelID.MatchString(b.Channel) {
			return fmt.Errorf("slack_bot.channel must be a channel ID such as C0123456789, not a name")
		}
		if b.AIQuestions || b.OwnerReminders || len(b.Owners) > 0 {
			if b.AppToken == "" || !slackTeamID.MatchString(b.TeamID) {
				return fmt.Errorf("enabling Slack owner actions or AI questions requires slack_bot.app_token and a workspace team_id")
			}
		}
		if b.OwnerReminders && len(b.Owners) == 0 {
			return fmt.Errorf("slack_bot.owner_reminders requires an owners mapping")
		}
		for owner, id := range b.Owners {
			if strings.TrimSpace(owner) == "" || !slackUserID.MatchString(id) {
				return fmt.Errorf("slack_bot.owners must map non-empty owner tags to Slack user IDs")
			}
		}
		if b.ReminderLead != "" {
			if d, err := time.ParseDuration(b.ReminderLead); err != nil || d <= 0 || d > 30*24*time.Hour {
				return fmt.Errorf("slack_bot.reminder_lead must be a positive duration up to 720h")
			}
		}
		if b.Policy != "" && b.Inventory == "" {
			return fmt.Errorf("slack_bot.policy requires slack_bot.inventory")
		}
		if b.AIQuestions {
			if !b.AllowAIDataSharing || len(b.AIUsers) == 0 || c.AI.Provider == "" || c.AI.Model == "" {
				return fmt.Errorf("slack_bot.ai_questions requires allow_ai_data_sharing, ai_users, ai.provider and ai.model")
			}
			for _, id := range b.AIUsers {
				if !slackUserID.MatchString(id) {
					return fmt.Errorf("slack_bot.ai_users requires Slack user IDs")
				}
			}
		}
	}
	if c.AnomalyMinImpact < 0 {
		return fmt.Errorf("anomaly_min_impact must not be negative")
	}
	if c.CostMetric != "" && c.CostMetric != "amortized" && c.CostMetric != "actual" {
		return fmt.Errorf("invalid cost_metric %q (use amortized or actual)", c.CostMetric)
	}
	validClouds := map[string]bool{"aws": true, "azure": true, "gcp": true, "all": true}
	if !validClouds[c.Cloud] {
		return fmt.Errorf("invalid cloud provider: %s (use aws, azure, gcp, or all)", c.Cloud)
	}
	return nil
}
