// Package finops provides a public API for the FinOps Dashboard library.
//
// This package is designed to be imported by external applications such as
// Temporal workers, Lambda functions, or other automation systems.
//
// Example usage:
//
//	import "github.com/BlZvi/finops-dashboard/pkg/finops"
//
//	func main() {
//	    ctx := context.Background()
//
//	    // Create AWS client
//	    client, _ := finops.NewAWSClient(ctx, finops.AWSConfig{
//	        Profile: "production",
//	    })
//
//	    // Get cost data
//	    costData, _ := client.GetCostData(ctx, finops.CostOptions{
//	        TimeRangeDays: 30,
//	        Tags: map[string]string{"Environment": "production"},
//	    })
//
//	    // Export to PDF
//	    finops.ExportPDF(costData, "report.pdf")
//	}
package finops

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/export"
	"github.com/BlZvi/finops-dashboard/internal/providers/aws"
	"github.com/BlZvi/finops-dashboard/internal/providers/azure"
	"github.com/BlZvi/finops-dashboard/internal/providers/gcp"
)

// Re-export core types for public API
type (
	// Account represents a cloud account.
	Account = core.Account

	// CostData contains cost information.
	CostData = core.CostData

	// Budget represents a budget.
	Budget = core.Budget

	// ServiceCost represents cost for a service.
	ServiceCost = core.ServiceCost

	// TrendPoint represents a point in cost trend.
	TrendPoint = core.TrendPoint

	// ComputeInstance represents a compute instance.
	ComputeInstance = core.ComputeInstance

	// ComputeInstanceSummary represents compute summary.
	ComputeInstanceSummary = core.ComputeInstanceSummary

	// AuditReport contains audit results.
	AuditReport = core.AuditReport

	// AccountData contains all data for an account.
	AccountData = core.AccountData

	// Extended audit types
	NATGatewayInfo  = core.NATGatewayInfo
	SnapshotInfo    = core.SnapshotInfo
	RDSInstanceInfo = core.RDSInstanceInfo
	ECSServiceInfo  = core.ECSServiceInfo
)

// Cloud constants
const (
	CloudAWS   = core.CloudAWS
	CloudAzure = core.CloudAzure
	CloudGCP   = core.CloudGCP
)

// AWSConfig configures the AWS client.
type AWSConfig struct {
	Profile              string   // AWS CLI profile name
	Region               string   // Default region
	RoleARN              string   // Role ARN for AssumeRole
	WebIdentityTokenFile string   // Token file for web identity
	WebIdentityToken     string   // Raw token string
	ExternalID           string   // External ID for cross-account
	Regions              []string // Regions to check for resources

	// Static credentials (optional)
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

// GCPConfig configures the GCP client.
type GCPConfig struct {
	ProjectID       string // GCP Project ID (optional if running on GCE/GKE)
	CredentialsFile string // Path to service account JSON key (optional if using ADC)
}

// AzureConfig configures the Azure client.
type AzureConfig struct {
	SubscriptionID string // Azure Subscription ID
	TenantID       string // Azure Tenant ID (optional for DefaultCredential)
	ClientID       string // Service Principal Client ID (optional)
	ClientSecret   string // Service Principal Client Secret (optional)
	// If ClientID/Secret not provided, uses DefaultAzureCredential (CLI, Managed Identity, etc.)
}

// CostOptions configures cost data retrieval.
type CostOptions struct {
	TimeRangeDays int               // Time range in days (0 = current month)
	Tags          map[string]string // Tag filters
}

// AuditOptions configures audit operations.
type AuditOptions struct {
	Regions       []string // Regions to audit
	CheckUntagged bool     // Check for untagged resources
	CheckStopped  bool     // Check for stopped instances
	CheckUnused   bool     // Check for unused resources
}

// Client is the main interface for interacting with cloud providers.
type Client interface {
	// GetAccounts returns accessible accounts.
	GetAccounts(ctx context.Context) ([]Account, error)

	// GetCostData retrieves cost data for an account.
	GetCostData(ctx context.Context, accountID string, opts CostOptions) (*CostData, error)

	// GetTrend retrieves cost trend for an account.
	GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]TrendPoint, error)

	// GetComputeSummary retrieves compute instance summary.
	GetComputeSummary(ctx context.Context, accountID string, regions []string) (*ComputeInstanceSummary, error)

	// GetBudgets retrieves budgets for an account.
	GetBudgets(ctx context.Context, accountID string) ([]Budget, error)

	// RunAudit performs a FinOps audit.
	RunAudit(ctx context.Context, accountID string, opts AuditOptions) (*AuditReport, error)
}

// awsClient wraps the AWS provider.
type awsClient struct {
	provider *aws.Provider
	config   AWSConfig
}

// NewAWSClient creates a new AWS client.
func NewAWSClient(ctx context.Context, cfg AWSConfig) (Client, error) {
	provider, err := aws.NewProvider(ctx, aws.AuthConfig{
		Profile:              cfg.Profile,
		Region:               cfg.Region,
		RoleARN:              cfg.RoleARN,
		WebIdentityTokenFile: cfg.WebIdentityTokenFile,
		WebIdentityToken:     cfg.WebIdentityToken,
		ExternalID:           cfg.ExternalID,
		AccessKeyID:          cfg.AccessKeyID,
		SecretAccessKey:      cfg.SecretAccessKey,
		SessionToken:         cfg.SessionToken,
	})
	if err != nil {
		return nil, err
	}

	return &awsClient{
		provider: provider,
		config:   cfg,
	}, nil
}

func (c *awsClient) GetAccounts(ctx context.Context) ([]Account, error) {
	return c.provider.GetAccounts(ctx)
}

func (c *awsClient) GetCostData(ctx context.Context, accountID string, opts CostOptions) (*CostData, error) {
	return c.provider.GetCostData(ctx, accountID, core.CostFilter{
		Tags:      opts.Tags,
		TimeRange: core.TimeRange{Days: opts.TimeRangeDays},
	})
}

func (c *awsClient) GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]TrendPoint, error) {
	return c.provider.GetTrend(ctx, accountID, months, tags)
}

func (c *awsClient) GetComputeSummary(ctx context.Context, accountID string, regions []string) (*ComputeInstanceSummary, error) {
	if len(regions) == 0 {
		regions = c.config.Regions
	}
	return c.provider.GetComputeSummary(ctx, accountID, regions)
}

func (c *awsClient) GetBudgets(ctx context.Context, accountID string) ([]Budget, error) {
	return c.provider.GetBudgets(ctx, accountID)
}

func (c *awsClient) RunAudit(ctx context.Context, accountID string, opts AuditOptions) (*AuditReport, error) {
	regions := opts.Regions
	if len(regions) == 0 {
		regions = c.config.Regions
	}
	return c.provider.RunAudit(ctx, accountID, core.AuditOptions{
		Regions:       regions,
		CheckUntagged: opts.CheckUntagged,
		CheckStopped:  opts.CheckStopped,
		CheckUnused:   opts.CheckUnused,
	})
}

// gcpClient wraps the GCP provider.
type gcpClient struct {
	provider *gcp.Provider
	config   GCPConfig
}

// NewGCPClient creates a new GCP client.
func NewGCPClient(ctx context.Context, cfg GCPConfig) (Client, error) {
	provider, err := gcp.NewProvider(ctx, cfg.ProjectID, cfg.CredentialsFile)
	if err != nil {
		return nil, err
	}

	return &gcpClient{
		provider: provider,
		config:   cfg,
	}, nil
}

func (c *gcpClient) GetAccounts(ctx context.Context) ([]Account, error) {
	return c.provider.GetAccounts(ctx)
}

func (c *gcpClient) GetCostData(ctx context.Context, accountID string, opts CostOptions) (*CostData, error) {
	return c.provider.GetCostData(ctx, accountID, core.CostFilter{
		Tags:      opts.Tags,
		TimeRange: core.TimeRange{Days: opts.TimeRangeDays},
	})
}

func (c *gcpClient) GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]TrendPoint, error) {
	return c.provider.GetTrend(ctx, accountID, months, tags)
}

func (c *gcpClient) GetComputeSummary(ctx context.Context, accountID string, regions []string) (*ComputeInstanceSummary, error) {
	return c.provider.GetComputeSummary(ctx, accountID, regions)
}

func (c *gcpClient) GetBudgets(ctx context.Context, accountID string) ([]Budget, error) {
	return c.provider.GetBudgets(ctx, accountID)
}

func (c *gcpClient) RunAudit(ctx context.Context, accountID string, opts AuditOptions) (*AuditReport, error) {
	return c.provider.RunAudit(ctx, accountID, core.AuditOptions{
		CheckStopped: opts.CheckStopped,
	})
}

// azureClient wraps the Azure provider.
type azureClient struct {
	provider *azure.Provider
	config   AzureConfig
}

// NewAzureClient creates a new Azure client.
func NewAzureClient(ctx context.Context, cfg AzureConfig) (Client, error) {
	provider, err := azure.NewProvider(ctx, azure.AuthConfig{
		SubscriptionID: cfg.SubscriptionID,
		TenantID:       cfg.TenantID,
		ClientID:       cfg.ClientID,
		ClientSecret:   cfg.ClientSecret,
	})
	if err != nil {
		return nil, err
	}

	return &azureClient{
		provider: provider,
		config:   cfg,
	}, nil
}

func (c *azureClient) GetAccounts(ctx context.Context) ([]Account, error) {
	return c.provider.GetAccounts(ctx)
}

func (c *azureClient) GetCostData(ctx context.Context, accountID string, opts CostOptions) (*CostData, error) {
	return c.provider.GetCostData(ctx, accountID, core.CostFilter{
		Tags:      opts.Tags,
		TimeRange: core.TimeRange{Days: opts.TimeRangeDays},
	})
}

func (c *azureClient) GetTrend(ctx context.Context, accountID string, months int, tags map[string]string) ([]TrendPoint, error) {
	return c.provider.GetTrend(ctx, accountID, months, tags)
}

func (c *azureClient) GetComputeSummary(ctx context.Context, accountID string, regions []string) (*ComputeInstanceSummary, error) {
	return c.provider.GetComputeSummary(ctx, accountID, regions)
}

func (c *azureClient) GetBudgets(ctx context.Context, accountID string) ([]Budget, error) {
	return c.provider.GetBudgets(ctx, accountID)
}

func (c *azureClient) RunAudit(ctx context.Context, accountID string, opts AuditOptions) (*AuditReport, error) {
	return c.provider.RunAudit(ctx, accountID, core.AuditOptions{
		CheckUntagged: opts.CheckUntagged,
		CheckStopped:  opts.CheckStopped,
	})
}

// GetAvailableAWSProfiles returns all configured AWS CLI profiles.
func GetAvailableAWSProfiles() ([]string, error) {
	return aws.GetAvailableProfiles()
}

// FetchAllAccountsData fetches cost data for multiple AWS profiles.
func FetchAllAccountsData(ctx context.Context, profiles []string, opts CostOptions, regions []string) ([]AccountData, error) {
	var results []AccountData

	for _, profile := range profiles {
		client, err := NewAWSClient(ctx, AWSConfig{
			Profile: profile,
			Regions: regions,
		})
		if err != nil {
			results = append(results, AccountData{
				Account: Account{Name: profile, Cloud: CloudAWS},
				Success: false,
				Error:   err,
			})
			continue
		}

		accounts, err := client.GetAccounts(ctx)
		if err != nil {
			results = append(results, AccountData{
				Account: Account{Name: profile, Cloud: CloudAWS},
				Success: false,
				Error:   err,
			})
			continue
		}

		for _, account := range accounts {
			costData, err := client.GetCostData(ctx, account.ID, opts)
			if err != nil {
				results = append(results, AccountData{
					Account: account,
					Success: false,
					Error:   err,
				})
				continue
			}

			computeSummary, _ := client.GetComputeSummary(ctx, account.ID, regions)
			budgets, _ := client.GetBudgets(ctx, account.ID)
			costData.Budgets = budgets

			results = append(results, AccountData{
				Account:        account,
				CostData:       *costData,
				ComputeSummary: computeSummary,
				Success:        true,
			})
		}
	}

	return results, nil
}

// Export functions

// ExportConfig configures export operations.
type ExportConfig struct {
	// Local file options
	OutputDir string

	// S3 options
	S3Bucket  string
	S3Prefix  string
	S3Profile string

	// Slack options
	SlackToken   string
	SlackChannel string
}

// ExportCSV exports data to CSV format.
func ExportCSV(data []AccountData, filename string, cfg ExportConfig) (string, error) {
	var buf bytes.Buffer
	if err := export.ExportCSV(data, &buf); err != nil {
		return "", err
	}

	handler := export.NewHandler(
		export.WithLocalDir(cfg.OutputDir),
		export.WithS3(cfg.S3Bucket, cfg.S3Prefix, cfg.S3Profile),
		export.WithSlack(cfg.SlackToken, cfg.SlackChannel),
	)

	result, err := handler.Save(context.Background(), buf.Bytes(), filename, "text/csv")
	if err != nil {
		return "", err
	}
	return result.Destination, nil
}

// ExportJSON exports data to JSON format.
func ExportJSON(data []AccountData, filename string, cfg ExportConfig) (string, error) {
	var buf bytes.Buffer
	if err := export.ExportJSON(data, &buf); err != nil {
		return "", err
	}

	handler := export.NewHandler(
		export.WithLocalDir(cfg.OutputDir),
		export.WithS3(cfg.S3Bucket, cfg.S3Prefix, cfg.S3Profile),
		export.WithSlack(cfg.SlackToken, cfg.SlackChannel),
	)

	result, err := handler.Save(context.Background(), buf.Bytes(), filename, "application/json")
	if err != nil {
		return "", err
	}
	return result.Destination, nil
}

// ExportPDF exports data to PDF format.
func ExportPDF(data []AccountData, filename string, cfg ExportConfig) (string, error) {
	var buf bytes.Buffer
	if err := export.ExportCostPDF(data, &buf, export.DefaultPDFOptions()); err != nil {
		return "", err
	}

	handler := export.NewHandler(
		export.WithLocalDir(cfg.OutputDir),
		export.WithS3(cfg.S3Bucket, cfg.S3Prefix, cfg.S3Profile),
		export.WithSlack(cfg.SlackToken, cfg.SlackChannel),
	)

	result, err := handler.Save(context.Background(), buf.Bytes(), filename, "application/pdf")
	if err != nil {
		return "", err
	}
	return result.Destination, nil
}

// ExportAuditPDF exports audit reports to PDF format.
func ExportAuditPDF(reports []AuditReport, filename string, cfg ExportConfig) (string, error) {
	var buf bytes.Buffer
	if err := export.ExportAuditPDF(reports, &buf, export.DefaultPDFOptions()); err != nil {
		return "", err
	}

	handler := export.NewHandler(
		export.WithLocalDir(cfg.OutputDir),
		export.WithS3(cfg.S3Bucket, cfg.S3Prefix, cfg.S3Profile),
		export.WithSlack(cfg.SlackToken, cfg.SlackChannel),
	)

	result, err := handler.Save(context.Background(), buf.Bytes(), filename, "application/pdf")
	if err != nil {
		return "", err
	}
	return result.Destination, nil
}

// ExportToSlack sends data directly to Slack.
func ExportToSlack(data []AccountData, filename, channel, token string) (string, error) {
	var buf bytes.Buffer
	if err := export.ExportJSON(data, &buf); err != nil {
		return "", err
	}

	handler := export.NewHandler(export.WithSlack(token, channel))
	result, err := handler.Save(context.Background(), buf.Bytes(), filename, "application/json")
	if err != nil {
		return "", err
	}
	return result.Destination, nil
}

// ExportToS3 uploads data to S3.
func ExportToS3(data []AccountData, filename, bucket, prefix, profile string) (string, error) {
	var buf bytes.Buffer
	if err := export.ExportJSON(data, &buf); err != nil {
		return "", err
	}

	handler := export.NewHandler(export.WithS3(bucket, prefix, profile))
	result, err := handler.Save(context.Background(), buf.Bytes(), filename, "application/json")
	if err != nil {
		return "", err
	}
	return result.Destination, nil
}

// writeFile reports a failed close too: a full disk may only show up there.
func writeFile(path string, write func(io.Writer) error) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	return errors.Join(write(f), f.Close())
}

// WriteCSVToFile writes CSV to a local file.
func WriteCSVToFile(data []AccountData, filepath string) error {
	return writeFile(filepath, func(f io.Writer) error { return export.ExportCSV(data, f) })
}

// WriteJSONToFile writes JSON to a local file.
func WriteJSONToFile(data []AccountData, filepath string) error {
	return writeFile(filepath, func(f io.Writer) error { return export.ExportJSON(data, f) })
}

// WritePDFToFile writes PDF to a local file.
func WritePDFToFile(data []AccountData, filepath string) error {
	return writeFile(filepath, func(f io.Writer) error { return export.ExportCostPDF(data, f, export.DefaultPDFOptions()) })
}

// MultiCloudConfig configures multi-cloud data fetching.
type MultiCloudConfig struct {
	// AWS configuration
	AWSProfiles             []string // AWS CLI profiles to use
	AWSRegions              []string
	AWSRoleARN              string
	AWSWebIdentityTokenFile string
	AWSWebIdentityToken     string
	AWSAccessKeyID          string
	AWSSecretAccessKey      string
	AWSSessionToken         string

	// Azure configuration
	AzureSubscriptionID string
	AzureTenantID       string
	AzureClientID       string
	AzureClientSecret   string

	// GCP configuration
	GCPProjectID       string
	GCPCredentialsFile string

	// Common options
	TimeRangeDays int
	Tags          map[string]string
	IncludeAudit  bool
}

// MultiCloudResult contains results from all cloud providers.
type MultiCloudResult struct {
	AWS   []AccountData
	Azure []AccountData
	GCP   []AccountData
	All   []AccountData // Combined results

	// Aggregated totals
	TotalCurrentCost  float64
	TotalPreviousCost float64
	OverallMoM        float64 // Month-over-Month change percentage
}

// FetchMultiCloudData fetches data from multiple cloud providers concurrently.
func FetchMultiCloudData(ctx context.Context, cfg MultiCloudConfig) (*MultiCloudResult, error) {
	result := &MultiCloudResult{}

	// Fetch AWS data
	if len(cfg.AWSProfiles) > 0 || cfg.AWSAccessKeyID != "" {
		profiles := cfg.AWSProfiles
		if len(profiles) == 0 {
			profiles = []string{"default"}
		}

		for _, profile := range profiles {
			client, err := NewAWSClient(ctx, AWSConfig{
				Profile:              profile,
				Regions:              cfg.AWSRegions,
				RoleARN:              cfg.AWSRoleARN,
				WebIdentityTokenFile: cfg.AWSWebIdentityTokenFile,
				WebIdentityToken:     cfg.AWSWebIdentityToken,
				AccessKeyID:          cfg.AWSAccessKeyID,
				SecretAccessKey:      cfg.AWSSecretAccessKey,
				SessionToken:         cfg.AWSSessionToken,
			})
			if err != nil {
				result.AWS = append(result.AWS, AccountData{
					Account: Account{Name: profile, Cloud: core.CloudAWS},
					Success: false,
					Error:   err,
				})
				continue
			}

			data := fetchClientData(ctx, client, cfg)
			data.Account.Cloud = core.CloudAWS
			result.AWS = append(result.AWS, data)
		}
	}

	// Fetch Azure data
	if cfg.AzureSubscriptionID != "" {
		client, err := NewAzureClient(ctx, AzureConfig{
			SubscriptionID: cfg.AzureSubscriptionID,
			TenantID:       cfg.AzureTenantID,
			ClientID:       cfg.AzureClientID,
			ClientSecret:   cfg.AzureClientSecret,
		})
		if err != nil {
			result.Azure = append(result.Azure, AccountData{
				Account: Account{Name: cfg.AzureSubscriptionID, Cloud: core.CloudAzure},
				Success: false,
				Error:   err,
			})
		} else {
			data := fetchClientData(ctx, client, cfg)
			data.Account.Cloud = core.CloudAzure
			result.Azure = append(result.Azure, data)
		}
	}

	// Fetch GCP data
	if cfg.GCPProjectID != "" {
		client, err := NewGCPClient(ctx, GCPConfig{
			ProjectID:       cfg.GCPProjectID,
			CredentialsFile: cfg.GCPCredentialsFile,
		})
		if err != nil {
			result.GCP = append(result.GCP, AccountData{
				Account: Account{Name: cfg.GCPProjectID, Cloud: core.CloudGCP},
				Success: false,
				Error:   err,
			})
		} else {
			data := fetchClientData(ctx, client, cfg)
			data.Account.Cloud = core.CloudGCP
			result.GCP = append(result.GCP, data)
		}
	}

	// Combine all results
	result.All = append(result.All, result.AWS...)
	result.All = append(result.All, result.Azure...)
	result.All = append(result.All, result.GCP...)

	// Calculate totals and MoM
	for _, data := range result.All {
		if data.Success {
			result.TotalCurrentCost += data.CostData.CurrentPeriodCost
			result.TotalPreviousCost += data.CostData.PreviousPeriodCost
		}
	}

	if result.TotalPreviousCost > 0 {
		result.OverallMoM = ((result.TotalCurrentCost - result.TotalPreviousCost) / result.TotalPreviousCost) * 100
	}

	return result, nil
}

// fetchClientData fetches data from a single client.
func fetchClientData(ctx context.Context, client Client, cfg MultiCloudConfig) AccountData {
	accounts, err := client.GetAccounts(ctx)
	if err != nil || len(accounts) == 0 {
		return AccountData{
			Success: false,
			Error:   err,
		}
	}

	account := accounts[0]
	costData, err := client.GetCostData(ctx, account.ID, CostOptions{
		TimeRangeDays: cfg.TimeRangeDays,
		Tags:          cfg.Tags,
	})
	if err != nil {
		return AccountData{
			Account: account,
			Success: false,
			Error:   err,
		}
	}

	// Get trend for MoM
	trend, _ := client.GetTrend(ctx, account.ID, 6, cfg.Tags)

	// Get compute summary
	computeSummary, _ := client.GetComputeSummary(ctx, account.ID, nil)

	// Get budgets
	budgets, _ := client.GetBudgets(ctx, account.ID)
	costData.Budgets = budgets

	data := AccountData{
		Account:        account,
		CostData:       *costData,
		Trend:          trend,
		ComputeSummary: computeSummary,
		Success:        true,
	}

	// Run audit if requested
	if cfg.IncludeAudit {
		audit, _ := client.RunAudit(ctx, account.ID, AuditOptions{
			CheckUntagged: true,
			CheckStopped:  true,
			CheckUnused:   true,
		})
		data.Audit = audit
	}

	return data
}

// CalculateMoM calculates Month-over-Month change percentage.
func CalculateMoM(current, previous float64) float64 {
	if previous == 0 {
		if current > 0 {
			return 100 // Infinite increase represented as 100%
		}
		return 0
	}
	return ((current - previous) / previous) * 100
}

// MoMSummary provides a summary of MoM changes.
type MoMSummary struct {
	Account        string
	Cloud          string
	CurrentCost    float64
	PreviousCost   float64
	MoMChange      float64 // Percentage
	TrendDirection string  // "up", "down", "stable"
	MonthlyTrend   []TrendPoint
}

// GetMoMSummaries returns MoM summaries for all accounts.
func GetMoMSummaries(data []AccountData) []MoMSummary {
	var summaries []MoMSummary

	for _, d := range data {
		if !d.Success {
			continue
		}

		mom := CalculateMoM(d.CostData.CurrentPeriodCost, d.CostData.PreviousPeriodCost)
		direction := "stable"
		if mom > 5 {
			direction = "up"
		} else if mom < -5 {
			direction = "down"
		}

		summaries = append(summaries, MoMSummary{
			Account:        d.Account.Name,
			Cloud:          string(d.Account.Cloud),
			CurrentCost:    d.CostData.CurrentPeriodCost,
			PreviousCost:   d.CostData.PreviousPeriodCost,
			MoMChange:      mom,
			TrendDirection: direction,
			MonthlyTrend:   d.Trend,
		})
	}

	return summaries
}
