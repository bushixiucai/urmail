package backupauto

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// S3ObjectStore can check an exact object's length before streaming its bytes.
type S3ObjectStore interface {
	OffsiteStore
	HeadSize(context.Context, string) (int64, error)
}

// OpenS3ObjectStore uses the existing SigV4 transport and pins all reads and
// writes to the configured destination, including when a server redirects.
func OpenS3ObjectStore(uri string, creds S3Credentials) (S3ObjectStore, error) {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "s3" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("expected an S3 bucket and optional prefix")
	}
	s, err := NewS3Store(u.Host, strings.TrimPrefix(u.Path, "/"), creds)
	if err != nil {
		return nil, err
	}
	store := s.(*s3Store)
	client := *store.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	store.client = &client
	return store, nil
}

func (s *s3Store) HeadSize(ctx context.Context, name string) (int64, error) {
	resp, err := s.do(ctx, http.MethodHead, name, nil, -1, "")
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 0 {
		return 0, errors.New("S3 object length unavailable")
	}
	return resp.ContentLength, nil
}
