package svcpipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"starline/internal/svcproto"
)

// DefaultClientTimeout is the default deadline applied to a single IPC request.
const DefaultClientTimeout = 15 * time.Second

// APIError represents an application-level failure returned by starline-svc.
type APIError struct {
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("starline-svc error (%s): %s", e.Code, e.Message)
	}
	return fmt.Sprintf("starline-svc error: %s", e.Message)
}

// ClientOptions configures a Named Pipe IPC Client.
type ClientOptions struct {
	PipeName      string
	Transport     Transport
	Timeout       time.Duration
	MaxFrameBytes int
}

// Client sends whitelisted JSON-line requests to starline-svc over a Named Pipe.
type Client struct {
	opts  ClientOptions
	seqID uint64
}

// NewClient constructs a Client with safe defaults.
func NewClient(opts ClientOptions) *Client {
	if opts.PipeName == "" {
		opts.PipeName = svcproto.DefaultPipeName
	}
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultClientTimeout
	}
	if opts.MaxFrameBytes <= 0 {
		opts.MaxFrameBytes = svcproto.MaxFrameBytes
	}
	if opts.Transport == nil {
		opts.Transport = newDefaultTransport("")
	}
	return &Client{opts: opts}
}

// Call executes one whitelisted IPC method over a fresh pipe connection.
func (c *Client) Call(ctx context.Context, method string, params any, out any) error {
	if !svcproto.IsAllowedMethod(method) {
		return fmt.Errorf("%w: %q", svcproto.ErrUnauthorizedMethod, method)
	}

	callCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		callCtx, cancel = context.WithTimeout(ctx, c.opts.Timeout)
		defer cancel()
	}

	conn, err := c.opts.Transport.Dial(callCtx, c.opts.PipeName)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	if deadline, ok := callCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("marshal params for %s: %w", method, err)
		}
		rawParams = b
	}

	id := fmt.Sprintf("req-%d", atomic.AddUint64(&c.seqID, 1))
	req := svcproto.Request{
		ID:     id,
		Method: method,
		Params: rawParams,
	}
	if err := svcproto.WriteFrameLimit(conn, req, c.opts.MaxFrameBytes); err != nil {
		return err
	}

	br := bufio.NewReaderSize(conn, svcproto.FrameReadBufferSize)
	line, err := svcproto.ReadFrameBuffered(br, c.opts.MaxFrameBytes)
	if err != nil {
		return err
	}
	var resp svcproto.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("decode ipc response: %w", err)
	}
	if resp.ID != "" && resp.ID != id {
		return errors.New("ipc response id mismatch")
	}
	if !resp.OK {
		return &APIError{Code: resp.Code, Message: resp.Error}
	}
	if out != nil && len(resp.Result) > 0 {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			return fmt.Errorf("decode %s result: %w", method, err)
		}
	}
	return nil
}

// Status queries the current status of the privileged service and managed kernel.
func (c *Client) Status(ctx context.Context) (svcproto.StatusResult, error) {
	var res svcproto.StatusResult
	err := c.Call(ctx, svcproto.MethodStatus, nil, &res)
	return res, err
}

// Start pushes configuration YAML bytes over the pipe and starts the kernel inside the service.
func (c *Client) Start(ctx context.Context, params svcproto.StartParams) (svcproto.StatusResult, error) {
	var res svcproto.StatusResult
	err := c.Call(ctx, svcproto.MethodStart, params, &res)
	return res, err
}

// Stop stops the kernel managed by the service.
func (c *Client) Stop(ctx context.Context) (svcproto.StatusResult, error) {
	var res svcproto.StatusResult
	err := c.Call(ctx, svcproto.MethodStop, nil, &res)
	return res, err
}

// Reload pushes new configuration YAML bytes to the service for atomic validation & reload.
func (c *Client) Reload(ctx context.Context, yamlBytes []byte) (svcproto.StatusResult, error) {
	var res svcproto.StatusResult
	err := c.Call(ctx, svcproto.MethodReload, svcproto.ReloadParams{YAML: yamlBytes}, &res)
	return res, err
}

// SetTUN enables or disables TUN mode inside the privileged service.
func (c *Client) SetTUN(ctx context.Context, enabled bool) (svcproto.StatusResult, error) {
	var res svcproto.StatusResult
	err := c.Call(ctx, svcproto.MethodSetTUN, svcproto.SetTUNParams{Enabled: enabled}, &res)
	return res, err
}

// UpgradeKernel requests a signed kernel upgrade strictly by release version string.
func (c *Client) UpgradeKernel(ctx context.Context, version string) (svcproto.UpgradeKernelResult, error) {
	var res svcproto.UpgradeKernelResult
	if err := svcproto.ValidateSemver(version); err != nil {
		return res, err
	}
	err := c.Call(ctx, svcproto.MethodUpgradeKernel, svcproto.UpgradeKernelParams{Version: version}, &res)
	return res, err
}

// UWPExempt toggles CheckNetIsolation loopback exemption for a validated UWP package family.
func (c *Client) UWPExempt(ctx context.Context, packageFamily string, enable bool) (svcproto.UWPExemptResult, error) {
	var res svcproto.UWPExemptResult
	if err := svcproto.ValidatePackageFamilyName(packageFamily); err != nil {
		return res, err
	}
	err := c.Call(ctx, svcproto.MethodUWPExempt, svcproto.UWPExemptParams{
		PackageFamily: packageFamily,
		Enable:        enable,
	}, &res)
	return res, err
}
