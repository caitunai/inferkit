package imageinput

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/rs/zerolog/log"

	"github.com/caitun/inferkit/services/imagetiming"
)

// Source uses Reader when present. URL then describes that file and is never fetched.
// Readers remain caller-owned. HTTP clients cannot supply arbitrary local paths.
type Source struct {
	Reader io.Reader
	URL    string
}

// ValidateURL checks the supported HTTP(S) image URL syntax.
func ValidateURL(raw string) error {
	_, err := parseSourceURL(raw)
	return err
}

func parseSourceURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.Join(ErrURL, err)
	}
	if (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Fragment != "" || len(raw) > 8192 {
		return nil, ErrURL
	}
	return u, nil
}

// NewDownloader constructs a shared, bounded download transport.
func NewDownloader(c Limits) *resty.Client {
	dialer := &net.Dialer{Timeout: min(c.Timeout, 5*time.Second), KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: dialer.DialContext, TLSHandshakeTimeout: 5 * time.Second,
		MaxIdleConns: c.MaxRequests, MaxIdleConnsPerHost: c.Concurrency,
		MaxConnsPerHost: c.MaxRequests, IdleConnTimeout: 90 * time.Second,
		ResponseHeaderTimeout: c.Timeout, MaxResponseHeaderBytes: 32 << 10,
	}
	return resty.NewWithClient(&http.Client{
		Transport: transport, Timeout: c.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 3 {
				return ErrURL
			}
			return ValidateURL(req.URL.String())
		},
	})
}

// Read prefers caller-owned bytes over downloading the source URL.
func Read(ctx context.Context, client *resty.Client, src Source, maxBytes int64) ([]byte, error) {
	if src.URL != "" {
		if err := ValidateURL(src.URL); err != nil {
			return nil, err
		}
	}
	if src.Reader != nil {
		imagetiming.RecordSourceBackend(ctx, imagetiming.SourceReader)
		return ReadLimited(src.Reader, maxBytes, ErrInput)
	}
	if src.URL == "" {
		return nil, ErrInput
	}
	imagetiming.RecordSourceBackend(ctx, imagetiming.SourceHTTP)
	response, err := client.R().SetContext(ctx).SetDoNotParseResponse(true).Get(src.URL)
	if err != nil {
		return nil, classifyDownloadError(err)
	}
	defer func() {
		if closeErr := response.RawBody().Close(); closeErr != nil {
			log.Debug().Err(closeErr).Msg("close image download")
		}
	}()
	if response.StatusCode() != http.StatusOK {
		return nil, &DownloadStatusError{
			Host:       response.RawResponse.Request.URL.Hostname(),
			StatusCode: response.StatusCode(), ContentType: response.Header().Get("Content-Type"),
		}
	}
	if response.RawResponse.ContentLength > maxBytes {
		return nil, ErrTooLarge
	}
	return ReadLimited(response.RawBody(), maxBytes, ErrDownload)
}

// ReadLimited rejects empty inputs and enforces an encoded byte limit.
func ReadLimited(reader io.Reader, limit int64, failure error) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, errors.Join(failure, err)
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	if len(data) == 0 {
		return nil, failure
	}
	return data, nil
}

// Limits bounds the shared download transport.
type Limits struct {
	Timeout     time.Duration
	MaxRequests int
	Concurrency int
}
