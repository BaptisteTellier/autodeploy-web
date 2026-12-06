package hmc

import (
	"context"
	"fmt"
	"io"
	"net/http"
)

// Download is an open file stream from the appliance. The caller must Close
// it. Its size is -1 when the appliance did not send one.
type Download struct {
	Body io.ReadCloser
	Size int64
	Type string
}

// OpenSupportBundle streams one support bundle.
func (c *Client) OpenSupportBundle(ctx context.Context, id string) (*Download, error) {
	return c.open(ctx, epOpenSupportBundle, []string{id})
}

// OpenHardwareReport streams the last hardware report.
func (c *Client) OpenHardwareReport(ctx context.Context) (*Download, error) {
	return c.open(ctx, epOpenHardwareReport, nil)
}

// open sends a GET without a size cap or client timeout (ctx bounds it) and
// never forwards a Range header, so the body is always the whole file.
func (c *Client) open(ctx context.Context, e Endpoint, args []string) (*Download, error) {
	req, err := c.newRequest(ctx, e, args, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "*/*")
	resp, err := c.stream.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %s", ErrUnreachable, scrub(err))
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode > 299 {
		return nil, c.finish(resp, nil)
	}
	return &Download{Body: resp.Body, Size: resp.ContentLength, Type: resp.Header.Get("Content-Type")}, nil
}
