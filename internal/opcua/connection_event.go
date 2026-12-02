package opcua

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/gopcua/opcua/ua"
	"opcua-ai-studio/internal/device"
)

// connectionOperation records the boundary of a logical SDK operation. A
// failed result may be local (e.g. endpoint selection), without a wire reply.
func (c *Client) connectionOperation(operation, detail string) func(string, error) {
	observer := c.options.Observer
	if observer == nil {
		return func(string, error) {}
	}
	start := time.Now()
	request := device.Event{Time: start, Protocol: device.ProtocolOPCUA, ConnectionID: c.connection,
		RequestID: c.seq.Add(1), Operation: operation, Detail: detail, Dir: device.DirTX, Status: device.StatusSent}
	observer.OnEvent(request)
	return func(result string, err error) {
		response := request
		response.Time = time.Now()
		response.RTT = response.Time.Sub(start)
		response.Dir = device.DirRX
		response.Status = device.StatusSuccess
		response.Detail = result
		if err != nil {
			response.Error = err.Error()
			var code ua.StatusCode
			var timeout net.Error
			switch {
			case errors.Is(err, context.Canceled):
				response.Status = device.StatusCancelled
			case errors.Is(err, context.DeadlineExceeded), errors.Is(err, ua.StatusBadTimeout),
				errors.Is(err, ua.StatusBadRequestTimeout), errors.As(err, &timeout) && timeout.Timeout():
				response.Status = device.StatusTimeout
			default:
				response.Status = device.StatusConnectionError
			}
			if errors.As(err, &code) {
				response.Detail += fmt.Sprintf(" · StatusCode 0x%08X", uint32(code))
			}
		}
		observer.OnEvent(response)
	}
}
