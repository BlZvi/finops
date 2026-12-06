package connect

import (
	"context"
	"fmt"

	"golang.org/x/oauth2"
	"google.golang.org/api/idtoken"
	"google.golang.org/api/impersonate"
)

// googleIDTokenSource returns a source of Google-signed ID tokens for audience.
// With serviceAccount set, tokens are minted for that service account through impersonation;
// otherwise from the ambient identity (GCE/GKE metadata server or ADC service account).
func googleIDTokenSource(ctx context.Context, audience, serviceAccount string) (oauth2.TokenSource, error) {
	if serviceAccount != "" {
		ts, err := impersonate.IDTokenSource(ctx, impersonate.IDTokenConfig{Audience: audience, TargetPrincipal: serviceAccount, IncludeEmail: true})
		if err != nil {
			return nil, fmt.Errorf("impersonate %s: %w", serviceAccount, err)
		}
		return ts, nil
	}
	ts, err := idtoken.NewTokenSource(ctx, audience)
	if err != nil {
		return nil, fmt.Errorf("google ID token (needs a service account identity; run on GCE/GKE or set service_account): %w", err)
	}
	return ts, nil
}

// idTokenRetriever adapts a token source to stscreds.IdentityTokenRetriever.
type idTokenRetriever struct{ ts oauth2.TokenSource }

func (r idTokenRetriever) GetIdentityToken() ([]byte, error) {
	t, err := r.ts.Token()
	if err != nil {
		return nil, err
	}
	return []byte(t.AccessToken), nil
}
