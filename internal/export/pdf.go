package export

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jung-kurt/gofpdf"

	"github.com/BlZvi/finops-dashboard/internal/core"
)

// PDFOptions configures PDF generation.
type PDFOptions struct {
	Title       string
	Author      string
	Subject     string
	PageSize    string // "A4", "Letter"
	Orientation string // "P" (portrait), "L" (landscape)
}

// DefaultPDFOptions returns default PDF options.
func DefaultPDFOptions() PDFOptions {
	return PDFOptions{
		Title:       "FinOps Dashboard Report",
		Author:      "FinOps Dashboard",
		Subject:     "Cost Analysis Report",
		PageSize:    "A4",
		Orientation: "L",
	}
}

// ExportCostPDF generates a PDF report for cost data.
func ExportCostPDF(data []core.AccountData, w io.Writer, opts PDFOptions) error {
	pdf := gofpdf.New(opts.Orientation, "mm", opts.PageSize, "")

	pdf.SetTitle(opts.Title, true)
	pdf.SetAuthor(opts.Author, true)
	pdf.SetSubject(opts.Subject, true)
	pdf.SetCreationDate(time.Now())

	pdf.AddPage()

	// Title
	pdf.SetFont("Arial", "B", 20)
	pdf.CellFormat(0, 15, "FinOps Cost Dashboard Report", "", 1, "C", false, 0, "")

	// Generated date
	pdf.SetFont("Arial", "", 10)
	pdf.SetTextColor(128, 128, 128)
	pdf.CellFormat(0, 8, fmt.Sprintf("Generated: %s", time.Now().Format("January 2, 2006 15:04 MST")), "", 1, "C", false, 0, "")
	pdf.Ln(5)

	// Reset text color
	pdf.SetTextColor(0, 0, 0)

	// Table header
	pdf.SetFont("Arial", "B", 10)
	pdf.SetFillColor(66, 133, 244) // Google blue
	pdf.SetTextColor(255, 255, 255)

	colWidths := []float64{35, 30, 35, 35, 25, 70, 50}
	headers := []string{"Profile", "Account ID", "Prev Period", "Curr Period", "% Change", "Top Services", "Budgets"}

	for i, header := range headers {
		pdf.CellFormat(colWidths[i], 8, header, "1", 0, "C", true, 0, "")
	}
	pdf.Ln(-1)

	// Table data
	pdf.SetFont("Arial", "", 9)
	pdf.SetTextColor(0, 0, 0)
	pdf.SetFillColor(245, 245, 245)

	fill := false
	for _, d := range data {
		if !d.Success {
			continue
		}

		// Calculate row height based on content
		services := formatServicesForPDF(d.CostData.ServiceCosts, 3)
		budgets := formatBudgetsForPDF(d.CostData.Budgets)
		lineCount := max(countLines(services), countLines(budgets), 1)
		rowHeight := float64(lineCount) * 5

		// Check if we need a new page
		if pdf.GetY()+rowHeight > 180 {
			pdf.AddPage()
			// Reprint header
			pdf.SetFont("Arial", "B", 10)
			pdf.SetFillColor(66, 133, 244)
			pdf.SetTextColor(255, 255, 255)
			for i, header := range headers {
				pdf.CellFormat(colWidths[i], 8, header, "1", 0, "C", true, 0, "")
			}
			pdf.Ln(-1)
			pdf.SetFont("Arial", "", 9)
			pdf.SetTextColor(0, 0, 0)
			fill = false
		}

		changeStr := "N/A"
		if d.CostData.PercentChange != nil {
			changeStr = fmt.Sprintf("%.1f%%", *d.CostData.PercentChange)
		}

		pdf.SetFillColor(245, 245, 245)

		// Profile
		pdf.CellFormat(colWidths[0], rowHeight, d.Account.Name, "1", 0, "L", fill, 0, "")
		// Account ID
		pdf.CellFormat(colWidths[1], rowHeight, truncate(d.Account.ID, 12), "1", 0, "L", fill, 0, "")
		// Previous period
		pdf.CellFormat(colWidths[2], rowHeight, fmt.Sprintf("$%.2f", d.CostData.PreviousPeriodCost), "1", 0, "R", fill, 0, "")
		// Current period
		pdf.CellFormat(colWidths[3], rowHeight, fmt.Sprintf("$%.2f", d.CostData.CurrentPeriodCost), "1", 0, "R", fill, 0, "")
		// % Change
		pdf.CellFormat(colWidths[4], rowHeight, changeStr, "1", 0, "R", fill, 0, "")

		// Services (multi-line)
		x := pdf.GetX()
		y := pdf.GetY()
		pdf.MultiCell(colWidths[5], 5, services, "1", "L", fill)
		pdf.SetXY(x+colWidths[5], y)

		// Budgets (multi-line)
		pdf.MultiCell(colWidths[6], 5, budgets, "1", "L", fill)

		fill = !fill
	}

	// Summary section
	pdf.Ln(10)
	pdf.SetFont("Arial", "B", 12)
	pdf.CellFormat(0, 8, "Summary", "", 1, "L", false, 0, "")

	pdf.SetFont("Arial", "", 10)
	totalCurrent := 0.0
	totalPrevious := 0.0
	accountCount := 0
	for _, d := range data {
		if d.Success {
			totalCurrent += d.CostData.CurrentPeriodCost
			totalPrevious += d.CostData.PreviousPeriodCost
			accountCount++
		}
	}

	pdf.CellFormat(0, 6, fmt.Sprintf("Total Accounts: %d", accountCount), "", 1, "L", false, 0, "")
	pdf.CellFormat(0, 6, fmt.Sprintf("Total Current Period: $%.2f", totalCurrent), "", 1, "L", false, 0, "")
	pdf.CellFormat(0, 6, fmt.Sprintf("Total Previous Period: $%.2f", totalPrevious), "", 1, "L", false, 0, "")

	if totalPrevious > 0 {
		change := ((totalCurrent - totalPrevious) / totalPrevious) * 100
		pdf.CellFormat(0, 6, fmt.Sprintf("Overall Change: %.1f%%", change), "", 1, "L", false, 0, "")
	}

	// Write to output
	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return fmt.Errorf("failed to generate PDF: %w", err)
	}

	_, err := w.Write(buf.Bytes())
	return err
}

// ExportAuditPDF generates a PDF report for audit data.
func ExportAuditPDF(reports []core.AuditReport, w io.Writer, opts PDFOptions) error {
	pdf := gofpdf.New(opts.Orientation, "mm", opts.PageSize, "")

	pdf.SetTitle("FinOps Audit Report", true)
	pdf.SetAuthor(opts.Author, true)
	pdf.SetCreationDate(time.Now())

	for _, report := range reports {
		pdf.AddPage()

		// Title
		pdf.SetFont("Arial", "B", 18)
		pdf.CellFormat(0, 12, fmt.Sprintf("FinOps Audit: %s", report.AccountID), "", 1, "C", false, 0, "")
		pdf.Ln(5)

		// Summary boxes
		pdf.SetFont("Arial", "B", 11)

		// Untagged resources
		addAuditSection(pdf, "Untagged Resources", len(report.UntaggedResources),
			func() {
				if len(report.UntaggedResources) == 0 {
					return
				}
				pdf.SetFont("Arial", "", 9)
				for _, r := range report.UntaggedResources {
					pdf.CellFormat(0, 5, fmt.Sprintf("• %s: %s (%s) - Missing: %s",
						r.Type, r.ID, r.Region, strings.Join(r.MissingTags, ", ")), "", 1, "L", false, 0, "")
				}
			})

		// Stopped instances
		addAuditSection(pdf, "Stopped VMs", len(report.StoppedInstances),
			func() {
				if len(report.StoppedInstances) == 0 {
					return
				}
				pdf.SetFont("Arial", "", 9)
				for _, i := range report.StoppedInstances {
					pdf.CellFormat(0, 5, fmt.Sprintf("• %s (%s) - %s", i.ID, i.Type, i.Region), "", 1, "L", false, 0, "")
				}
			})

		// Unused volumes
		addAuditSection(pdf, "Unattached disks", len(report.UnusedVolumes),
			func() {
				if len(report.UnusedVolumes) == 0 {
					return
				}
				pdf.SetFont("Arial", "", 9)
				for _, v := range report.UnusedVolumes {
					pdf.MultiCell(0, 5, fmt.Sprintf("%s (%s) - %s", v.ID, v.Region, v.Reason), "", "L", false)
				}
			})

		addAuditSection(pdf, "gp2 to gp3 reviews", len(report.GP2Volumes), func() {
			pdf.SetFont("Arial", "", 9)
			for _, v := range report.GP2Volumes {
				pdf.MultiCell(0, 5, fmt.Sprintf("%s (%s) - %s", v.ID, v.Region, v.Reason), "", "L", false)
			}
		})
		addAuditSection(pdf, "Unassociated public IPs", len(report.UnusedIPs),
			func() {
				if len(report.UnusedIPs) == 0 {
					return
				}
				pdf.SetFont("Arial", "", 9)
				for _, e := range report.UnusedIPs {
					pdf.MultiCell(0, 5, fmt.Sprintf("%s (%s) - %s", e.ID, e.Region, e.Reason), "", "L", false)
				}
			})

		if len(report.Errors) > 0 {
			addAuditSection(pdf, "Incomplete checks", len(report.Errors), func() {
				for _, e := range report.Errors {
					pdf.MultiCell(0, 5, fmt.Sprintf("%s %s", e.Check, e.Region), "", "L", false)
				}
			})
		}

		// Budget alerts
		addAuditSection(pdf, "Budget Alerts", len(report.BudgetAlerts),
			func() {
				if len(report.BudgetAlerts) == 0 {
					return
				}
				pdf.SetFont("Arial", "", 9)
				for _, b := range report.BudgetAlerts {
					overage := b.Actual - b.Limit
					pdf.CellFormat(0, 5, fmt.Sprintf("• %s: $%.2f/$%.2f (+$%.2f over)",
						b.Name, b.Actual, b.Limit, overage), "", 1, "L", false, 0, "")
				}
			})
	}

	var buf bytes.Buffer
	if err := pdf.Output(&buf); err != nil {
		return fmt.Errorf("failed to generate PDF: %w", err)
	}

	_, err := w.Write(buf.Bytes())
	return err
}

func addAuditSection(pdf *gofpdf.Fpdf, title string, count int, detailFn func()) {
	pdf.SetFont("Arial", "B", 11)

	color := []int{76, 175, 80} // Green
	if count > 0 {
		color = []int{255, 152, 0} // Orange
	}
	if count > 5 {
		color = []int{244, 67, 54} // Red
	}

	pdf.SetTextColor(color[0], color[1], color[2])
	pdf.CellFormat(0, 8, fmt.Sprintf("%s: %d", title, count), "", 1, "L", false, 0, "")
	pdf.SetTextColor(0, 0, 0)

	detailFn()
	pdf.Ln(3)
}

// Helper functions

func formatServicesForPDF(services []core.ServiceCost, limit int) string {
	var lines []string
	for i, s := range services {
		if i >= limit {
			break
		}
		lines = append(lines, fmt.Sprintf("%s: $%.2f", truncate(s.ServiceName, 25), s.Cost))
	}
	if len(lines) == 0 {
		return "No services"
	}
	return strings.Join(lines, "\n")
}

func formatBudgetsForPDF(budgets []core.Budget) string {
	if len(budgets) == 0 {
		return "No budgets"
	}
	var lines []string
	for _, b := range budgets {
		status := "OK"
		if b.Actual > b.Limit {
			status = "!"
		}
		lines = append(lines, fmt.Sprintf("%s: $%.0f/$%.0f %s", truncate(b.Name, 15), b.Actual, b.Limit, status))
	}
	return strings.Join(lines, "\n")
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}

func countLines(s string) int {
	if s == "" {
		return 1
	}
	return strings.Count(s, "\n") + 1
}

func max(a, b, c int) int {
	if a >= b && a >= c {
		return a
	}
	if b >= c {
		return b
	}
	return c
}
