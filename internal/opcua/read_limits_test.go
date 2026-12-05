package opcua

import (
	"context"
	"testing"
	"time"

	"github.com/gopcua/opcua/ua"
)

func TestReadAttributePagesAdaptsAndPreservesOrder(t *testing.T) {
	req := &ua.ReadRequest{TimestampsToReturn: ua.TimestampsToReturnBoth}
	// 300 points with three attributes each.
	for i := range 900 {
		req.NodesToRead = append(req.NodesToRead, &ua.ReadValueID{NodeID: ua.NewNumericNodeID(2, uint32(i))})
	}
	calls, rejected := 0, 0
	read := func(_ context.Context, page *ua.ReadRequest) (*ua.ReadResponse, error) {
		calls++
		if len(page.NodesToRead) > 100 {
			rejected++
			return nil, ua.StatusBadTooManyOperations
		}
		if page.TimestampsToReturn != req.TimestampsToReturn {
			t.Fatal("timestamps lost")
		}
		res := &ua.ReadResponse{}
		for _, item := range page.NodesToRead {
			res.Results = append(res.Results, &ua.DataValue{Status: ua.StatusCode(item.NodeID.IntID())})
		}
		return res, nil
	}
	values, limit, err := readAttributePages(t.Context(), req, 500, time.Second, read)
	if err != nil || len(values) != 900 || limit > 100 || rejected == 0 || calls <= rejected {
		t.Fatalf("values=%d limit=%d calls=%d rejected=%d err=%v", len(values), limit, calls, rejected, err)
	}
	for i, v := range values {
		if uint32(v.Status) != uint32(i) {
			t.Fatalf("out of order at %d", i)
		}
	}
}

func TestReadAttributePagesOneEntryAndMalformedResponse(t *testing.T) {
	req := &ua.ReadRequest{NodesToRead: []*ua.ReadValueID{{}, {}, {}}}
	values, _, err := readAttributePages(t.Context(), req, 1, time.Second, func(_ context.Context, page *ua.ReadRequest) (*ua.ReadResponse, error) {
		if len(page.NodesToRead) != 1 {
			t.Fatal("limit exceeded")
		}
		return &ua.ReadResponse{Results: []*ua.DataValue{{}}}, nil
	})
	if err != nil || len(values) != 3 {
		t.Fatalf("values=%v err=%v", values, err)
	}
	if _, _, err := readAttributePages(t.Context(), req, 3, time.Second, func(context.Context, *ua.ReadRequest) (*ua.ReadResponse, error) {
		return &ua.ReadResponse{}, nil
	}); err == nil {
		t.Fatal("malformed response accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := readAttributePages(ctx, req, 3, time.Second, func(context.Context, *ua.ReadRequest) (*ua.ReadResponse, error) {
		t.Fatal("cancelled read sent")
		return nil, nil
	}); err == nil {
		t.Fatal("cancellation ignored")
	}
}
