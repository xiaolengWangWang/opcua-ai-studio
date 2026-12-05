package opcua

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gopcua/opcua/ua"
)

const (
	defaultReadLimit = 500
	maxReadLimit     = 5000
	// Standard namespace-zero ServerCapabilities.OperationLimits.MaxNodesPerRead.
	maxNodesPerReadID = 11705
)

// discoverReadLimit is best effort: older servers need not expose OperationLimits.
func (c *Client) discoverReadLimit(ctx context.Context) int {
	res, err := c.client.Read(ctx, &ua.ReadRequest{NodesToRead: []*ua.ReadValueID{
		{NodeID: ua.NewNumericNodeID(0, maxNodesPerReadID), AttributeID: ua.AttributeIDValue},
	}})
	if err == nil && res != nil && len(res.Results) == 1 {
		v := res.Results[0]
		if v != nil && v.Value != nil && uint32(v.Status)&0xC0000000 == 0 {
			if n, ok := v.Value.Value().(uint32); ok && n > 0 {
				return int(min(n, uint32(maxReadLimit)))
			}
		}
	}
	return defaultReadLimit
}

// readAttributes bounds the actual ReadValueID entries (not the point count).
// A server can advertise no limit, or a stale limit; remember smaller limits
// learned from explicit service rejections for subsequent requests.
func (c *Client) readAttributes(ctx context.Context, req *ua.ReadRequest) ([]*ua.DataValue, error) {
	limit := int(c.readLimit.Load())
	if limit <= 0 {
		limit = defaultReadLimit
	}
	values, learned, err := readAttributePages(ctx, req, limit, c.options.Timeout, c.client.Read)
	for old := c.readLimit.Load(); old > int32(learned); old = c.readLimit.Load() {
		if c.readLimit.CompareAndSwap(old, int32(learned)) {
			break
		}
	}
	return values, err
}

// readAttributePages also supports servers limiting reads to one or two
// attributes, and preserves exact ordering across pages.
func readAttributePages(ctx context.Context, req *ua.ReadRequest, limit int, timeout time.Duration, read func(context.Context, *ua.ReadRequest) (*ua.ReadResponse, error)) ([]*ua.DataValue, int, error) {
	limit = max(1, limit)
	out := make([]*ua.DataValue, 0, len(req.NodesToRead))
	for start := 0; start < len(req.NodesToRead); {
		if err := ctx.Err(); err != nil {
			return nil, limit, err
		}
		end := min(start+limit, len(req.NodesToRead))
		pageCtx, cancel := context.WithTimeout(ctx, timeout)
		res, err := read(pageCtx, &ua.ReadRequest{MaxAge: req.MaxAge, TimestampsToReturn: req.TimestampsToReturn, NodesToRead: req.NodesToRead[start:end]})
		cancel()
		if err != nil {
			if ctx.Err() == nil && end-start > 1 && (errors.Is(err, ua.StatusBadTooManyOperations) || errors.Is(err, ua.StatusBadEncodingLimitsExceeded) || errors.Is(err, ua.StatusBadRequestTooLarge) || errors.Is(err, ua.StatusBadResponseTooLarge)) {
				limit = max(1, (end-start)/2)
				continue
			}
			return nil, limit, err
		}
		if res == nil || len(res.Results) != end-start {
			return nil, limit, fmt.Errorf("服务器读取结果数量不一致：预期 %d 项", end-start)
		}
		out = append(out, res.Results...)
		start = end
	}
	return out, limit, nil
}
