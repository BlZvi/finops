// Package export provides handlers for exporting data to various destinations.
package export

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/slack-go/slack"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// Handler manages export operations to various destinations.
type Handler struct {
	// Local file options
	LocalDir string

	// S3 options
	S3Bucket  string
	S3Prefix  string
	S3Profile string

	// Slack options
	SlackToken   string
	SlackChannel string
}

// NewHandler creates a new export handler with the given options.
func NewHandler(opts ...Option) *Handler {
	h := &Handler{
		LocalDir: ".",
	}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// Option is a function that configures an export handler.
type Option func(*Handler)

// WithLocalDir sets the local directory for file exports.
func WithLocalDir(dir string) Option {
	return func(h *Handler) { h.LocalDir = dir }
}

// WithS3 configures S3 export.
func WithS3(bucket, prefix, profile string) Option {
	return func(h *Handler) {
		h.S3Bucket = bucket
		h.S3Prefix = prefix
		h.S3Profile = profile
	}
}

// WithSlack configures Slack export.
func WithSlack(token, channel string) Option {
	return func(h *Handler) {
		h.SlackToken = token
		h.SlackChannel = channel
	}
}

// ExportResult contains the result of an export operation.
type ExportResult struct {
	Format      core.ExportFormat
	Destination string // File path, S3 URI, or Slack file ID
	Size        int64
	Error       error
}

// Save saves content to the configured destination(s).
func (h *Handler) Save(ctx context.Context, content []byte, filename string, contentType string) (*ExportResult, error) {
	// Determine destination priority: Slack > S3 > Local
	if h.SlackChannel != "" && h.SlackToken != "" {
		return h.saveToSlack(ctx, content, filename, contentType)
	}
	if h.S3Bucket != "" {
		return h.saveToS3(ctx, content, filename, contentType)
	}
	return h.saveToLocal(content, filename)
}

func (h *Handler) saveToLocal(content []byte, filename string) (*ExportResult, error) {
	if err := os.MkdirAll(h.LocalDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create directory: %w", err)
	}

	filepath := filepath.Join(h.LocalDir, filename)
	if err := os.WriteFile(filepath, content, 0644); err != nil {
		return nil, fmt.Errorf("failed to write file: %w", err)
	}

	return &ExportResult{
		Destination: filepath,
		Size:        int64(len(content)),
	}, nil
}

func (h *Handler) saveToS3(ctx context.Context, content []byte, filename string, contentType string) (*ExportResult, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithSharedConfigProfile(h.S3Profile))
	if err != nil {
		return nil, fmt.Errorf("failed to load AWS config: %w", err)
	}

	client := s3.NewFromConfig(cfg)

	key := filename
	if h.S3Prefix != "" {
		key = h.S3Prefix + "/" + filename
	}

	_, err = client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      aws.String(h.S3Bucket),
		Key:         aws.String(key),
		Body:        bytes.NewReader(content),
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to upload to S3: %w", err)
	}

	return &ExportResult{
		Destination: fmt.Sprintf("s3://%s/%s", h.S3Bucket, key),
		Size:        int64(len(content)),
	}, nil
}

func (h *Handler) saveToSlack(ctx context.Context, content []byte, filename string, contentType string) (*ExportResult, error) {
	client := slack.New(h.SlackToken)

	channel := h.SlackChannel
	// Remove # prefix if present
	if len(channel) > 0 && channel[0] == '#' {
		channel = channel[1:]
	}

	file, err := client.UploadFileContext(ctx, slack.UploadFileParameters{
		Channel:  channel,
		Filename: filename,
		FileSize: len(content),
		Reader:   bytes.NewReader(content),
	})
	if err != nil {
		return nil, fmt.Errorf("failed to upload to Slack: %w", err)
	}

	return &ExportResult{
		Destination: file.ID,
		Size:        int64(len(content)),
	}, nil
}

// ExportCSV exports account data to CSV format.
func ExportCSV(data []core.AccountData, w io.Writer) error {
	writer := csv.NewWriter(w)
	defer writer.Flush()

	// Write header
	header := []string{
		"Profile", "Account ID", "Cloud",
		"Previous Period Cost", "Current Period Cost", "% Change",
		"Top Services", "Budgets", "EC2 Summary",
	}
	if err := writer.Write(header); err != nil {
		return err
	}

	// Write data rows
	for _, d := range data {
		if !d.Success {
			continue
		}

		changeStr := "N/A"
		if d.CostData.PercentChange != nil {
			changeStr = fmt.Sprintf("%.1f%%", *d.CostData.PercentChange)
		}

		row := []string{
			d.Account.Name,
			d.Account.ID,
			string(d.Account.Cloud),
			fmt.Sprintf("%.2f", d.CostData.PreviousPeriodCost),
			fmt.Sprintf("%.2f", d.CostData.CurrentPeriodCost),
			changeStr,
			formatServicesForCSV(d.CostData.ServiceCosts),
			formatBudgetsForCSV(d.CostData.Budgets),
			formatComputeForCSV(d.ComputeSummary),
		}
		if err := writer.Write(row); err != nil {
			return err
		}
	}

	return nil
}

// ExportJSON exports account data to JSON format.
func ExportJSON(data []core.AccountData, w io.Writer) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(data)
}

// ExportAuditCSV exports audit report to CSV format.
func ExportAuditCSV(reports []core.AuditReport, w io.Writer) error {
	writer := csv.NewWriter(w)
	defer writer.Flush()

	header := []string{
		"Account ID", "Untagged Resources", "Stopped Instances",
		"Unused Volumes", "Unused IPs", "Budget Alerts", "gp2 migration reviews", "Incomplete checks",
	}
	if err := writer.Write(header); err != nil {
		return err
	}

	for _, r := range reports {
		row := []string{
			r.AccountID,
			fmt.Sprintf("%d", len(r.UntaggedResources)),
			fmt.Sprintf("%d", len(r.StoppedInstances)),
			fmt.Sprintf("%d", len(r.UnusedVolumes)),
			fmt.Sprintf("%d", len(r.UnusedIPs)),
			fmt.Sprintf("%d", len(r.BudgetAlerts)),
			fmt.Sprintf("%d", len(r.GP2Volumes)),
			fmt.Sprintf("%d", len(r.Errors)),
		}
		if err := writer.Write(row); err != nil {
			return err
		}
	}

	return nil
}

// ExportAuditJSON exports audit report to JSON format.
func ExportAuditJSON(reports []core.AuditReport, w io.Writer) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(reports)
}

// ExportTrendJSON exports trend data to JSON format.
func ExportTrendJSON(data []core.AccountData, w io.Writer) error {
	type trendExport struct {
		AccountID   string            `json:"account_id"`
		AccountName string            `json:"account_name"`
		Cloud       string            `json:"cloud"`
		Trend       []core.TrendPoint `json:"trend"`
	}

	var exports []trendExport
	for _, d := range data {
		if !d.Success || len(d.Trend) == 0 {
			continue
		}
		exports = append(exports, trendExport{
			AccountID:   d.Account.ID,
			AccountName: d.Account.Name,
			Cloud:       string(d.Account.Cloud),
			Trend:       d.Trend,
		})
	}

	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(exports)
}

// GenerateFilename creates a timestamped filename.
func GenerateFilename(base string, format core.ExportFormat) string {
	timestamp := time.Now().Format("2006-01-02_150405")
	ext := string(format)
	return fmt.Sprintf("%s_%s.%s", base, timestamp, ext)
}

// Helper functions

func formatServicesForCSV(services []core.ServiceCost) string {
	var lines []string
	for i, s := range services {
		if i >= 5 {
			break
		}
		lines = append(lines, fmt.Sprintf("%s: $%.2f", s.ServiceName, s.Cost))
	}
	return joinLines(lines)
}

func formatBudgetsForCSV(budgets []core.Budget) string {
	if len(budgets) == 0 {
		return "No budgets"
	}
	var lines []string
	for _, b := range budgets {
		status := "OK"
		if b.Actual > b.Limit {
			status = "EXCEEDED"
		}
		lines = append(lines, fmt.Sprintf("%s: $%.0f/$%.0f (%s)", b.Name, b.Actual, b.Limit, status))
	}
	return joinLines(lines)
}

func formatComputeForCSV(summary *core.ComputeInstanceSummary) string {
	if summary == nil {
		return "N/A"
	}
	return fmt.Sprintf("Running: %d, Stopped: %d", summary.Running, summary.Stopped)
}

func joinLines(lines []string) string {
	result := ""
	for i, line := range lines {
		if i > 0 {
			result += "\n"
		}
		result += line
	}
	return result
}
