package rules

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"cloud.google.com/go/storage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/BlZvi/finops-dashboard/internal/core"
	"github.com/BlZvi/finops-dashboard/internal/export"
	awsprov "github.com/BlZvi/finops-dashboard/internal/providers/aws"
	azprov "github.com/BlZvi/finops-dashboard/internal/providers/azure"
	gcpprov "github.com/BlZvi/finops-dashboard/internal/providers/gcp"
)

var contentTypes = map[string]string{"json": "application/json", "csv": "text/csv", "pdf": "application/pdf"}

// RenderReport builds the cost analysis for one account in each requested format.
// Window: last full month vs. month-to-date (provider default).
func RenderReport(ctx context.Context, prov core.CloudProvider, acct core.Account, formats []string) (map[string][]byte, error) {
	cd, err := prov.GetCostData(ctx, acct.ID, core.CostFilter{})
	if err != nil {
		return nil, err
	}
	if b, err := prov.GetBudgets(ctx, acct.ID); err == nil {
		cd.Budgets = b
	}
	data := []core.AccountData{{Account: acct, CostData: *cd, Success: true}}
	out := map[string][]byte{}
	for _, f := range formats {
		var buf bytes.Buffer
		switch f {
		case "json":
			err = export.ExportJSON(data, &buf)
		case "csv":
			err = export.ExportCSV(data, &buf)
		case "pdf":
			err = export.ExportCostPDF(data, &buf, export.DefaultPDFOptions())
		default:
			err = fmt.Errorf("unknown report format %q", f)
		}
		if err != nil {
			return nil, err
		}
		out[f] = buf.Bytes()
	}
	return out, nil
}

// UploadReport writes files to the cloud-native bucket at finops/<yyyy-mm>/<account>.<ext>.
func UploadReport(ctx context.Context, prov core.CloudProvider, par Params, acct core.Account, files map[string][]byte) ([]string, error) {
	month := time.Now().UTC().Format("2006-01")
	var dests []string
	for ext, content := range files {
		key := fmt.Sprintf("finops/%s/%s.%s", month, acct.ID, ext)
		switch p := prov.(type) {
		case *awsprov.Provider:
			if par.Bucket == "" {
				return dests, fmt.Errorf("report_export on aws requires params.bucket")
			}
			_, err := s3.NewFromConfig(p.Config()).PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(par.Bucket), Key: aws.String(key),
				Body: bytes.NewReader(content), ContentType: aws.String(contentTypes[ext])})
			if err != nil {
				return dests, err
			}
			dests = append(dests, "s3://"+par.Bucket+"/"+key)
		case *azprov.Provider:
			if par.StorageAccount == "" || par.Container == "" {
				return dests, fmt.Errorf("report_export on azure requires params.storage_account and params.container")
			}
			c, err := azblob.NewClient(fmt.Sprintf("https://%s.blob.core.windows.net/", par.StorageAccount), p.Credential(), nil)
			if err != nil {
				return dests, err
			}
			if _, err := c.UploadBuffer(ctx, par.Container, key, content, nil); err != nil {
				return dests, err
			}
			dests = append(dests, fmt.Sprintf("https://%s.blob.core.windows.net/%s/%s", par.StorageAccount, par.Container, key))
		case *gcpprov.Provider:
			if par.Bucket == "" {
				return dests, fmt.Errorf("report_export on gcp requires params.bucket")
			}
			c, err := storage.NewClient(ctx, p.Options()...)
			if err != nil {
				return dests, err
			}
			w := c.Bucket(par.Bucket).Object(key).NewWriter(ctx)
			w.ContentType = contentTypes[ext]
			_, werr := w.Write(content)
			cerr := w.Close()
			_ = c.Close()
			if werr != nil {
				return dests, werr
			}
			if cerr != nil {
				return dests, cerr
			}
			dests = append(dests, "gs://"+par.Bucket+"/"+key)
		default:
			return dests, fmt.Errorf("unsupported provider for report upload")
		}
	}
	return dests, nil
}
