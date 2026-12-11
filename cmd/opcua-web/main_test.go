package main

import (
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

type stubListener struct {
	addr net.Addr
}

func (l *stubListener) Accept() (net.Conn, error) {
	return nil, errors.New("stub listener does not accept connections")
}

func (l *stubListener) Close() error {
	return nil
}

func (l *stubListener) Addr() net.Addr {
	return l.addr
}

func TestListenHTTPUsesRequestedPortThenFallback(t *testing.T) {
	wantListener := &stubListener{
		addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9001},
	}
	var attempts []string

	listener, err := listenHTTPWith(9000, func(network, address string) (net.Listener, error) {
		if network != "tcp4" {
			t.Fatalf("network = %q, want tcp4", network)
		}
		attempts = append(attempts, address)
		if address == "127.0.0.1:9000" {
			return nil, fmt.Errorf("bind requested port: %w", syscall.EADDRINUSE)
		}
		if address == "127.0.0.1:9001" {
			return wantListener, nil
		}
		return nil, fmt.Errorf("unexpected address %q", address)
	})
	if err != nil {
		t.Fatalf("listenHTTPWith() error = %v", err)
	}
	if listener != wantListener {
		t.Fatalf("listener = %v, want listener bound to 127.0.0.1:9001", listener)
	}
	wantAttempts := []string{"127.0.0.1:9000", "127.0.0.1:9001"}
	if !reflect.DeepEqual(attempts, wantAttempts) {
		t.Fatalf("attempts = %v, want %v", attempts, wantAttempts)
	}
}

func TestListenHTTPUsesRequestedPortWhenAvailable(t *testing.T) {
	wantListener := &stubListener{
		addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 9000},
	}
	calls := 0

	listener, err := listenHTTPWith(9000, func(network, address string) (net.Listener, error) {
		calls++
		if network != "tcp4" || address != "127.0.0.1:9000" {
			t.Fatalf("listen(%q, %q), want tcp4 127.0.0.1:9000", network, address)
		}
		return wantListener, nil
	})
	if err != nil {
		t.Fatalf("listenHTTPWith() error = %v", err)
	}
	if listener != wantListener {
		t.Fatal("listenHTTPWith() did not return the listener for the requested port")
	}
	if calls != 1 {
		t.Fatalf("listen calls = %d, want 1", calls)
	}
}

func TestListenHTTPDynamicPort(t *testing.T) {
	listener, err := listenHTTPWith(0, net.Listen)
	if err != nil {
		t.Fatalf("listenHTTPWith(0) error = %v", err)
	}
	defer listener.Close()

	addr, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address type = %T, want *net.TCPAddr", listener.Addr())
	}
	if addr.IP.String() != "127.0.0.1" {
		t.Fatalf("listener IP = %s, want 127.0.0.1", addr.IP)
	}
	if addr.Port < 1 || addr.Port > 65535 {
		t.Fatalf("assigned port = %d, want 1..65535", addr.Port)
	}
}

func TestListenHTTPExhaustedRange(t *testing.T) {
	calls := 0
	listener, err := listenHTTPWith(9000, func(network, address string) (net.Listener, error) {
		calls++
		return nil, fmt.Errorf("bind %s: %w", address, syscall.EADDRINUSE)
	})
	if listener != nil {
		t.Fatalf("listener = %v, want nil", listener)
	}
	if err == nil {
		t.Fatal("listenHTTPWith() error = nil, want exhausted-range error")
	}
	if calls != 100 {
		t.Fatalf("listen calls = %d, want 100", calls)
	}
	if !strings.Contains(err.Error(), "9000-9099") {
		t.Fatalf("error = %q, want attempted range 9000-9099", err)
	}
	if !strings.Contains(err.Error(), "-port 0") {
		t.Fatalf("error = %q, want -port 0 suggestion", err)
	}
}

func TestListenHTTPDoesNotRetryNonAddressInUse(t *testing.T) {
	permissionErr := errors.New("permission denied")
	calls := 0

	listener, err := listenHTTPWith(9000, func(network, address string) (net.Listener, error) {
		calls++
		return nil, permissionErr
	})
	if listener != nil {
		t.Fatalf("listener = %v, want nil", listener)
	}
	if !errors.Is(err, permissionErr) {
		t.Fatalf("error = %v, want wrapped permission error", err)
	}
	if calls != 1 {
		t.Fatalf("listen calls = %d, want 1", calls)
	}
}

func TestListenHTTPStopsAtMaxPort(t *testing.T) {
	var attempts []string
	listener, err := listenHTTPWith(65535, func(network, address string) (net.Listener, error) {
		attempts = append(attempts, address)
		return nil, syscall.EADDRINUSE
	})
	if listener != nil {
		t.Fatalf("listener = %v, want nil", listener)
	}
	if err == nil {
		t.Fatal("listenHTTPWith() error = nil, want exhausted-range error")
	}
	wantAttempts := []string{"127.0.0.1:65535"}
	if !reflect.DeepEqual(attempts, wantAttempts) {
		t.Fatalf("attempts = %v, want %v", attempts, wantAttempts)
	}
	if !strings.Contains(err.Error(), "65535-65535") {
		t.Fatalf("error = %q, want attempted range 65535-65535", err)
	}
}

func TestListenHTTPRejectsInvalidPort(t *testing.T) {
	for _, port := range []int{-1, 65536} {
		t.Run(fmt.Sprintf("port_%d", port), func(t *testing.T) {
			calls := 0
			listener, err := listenHTTPWith(port, func(network, address string) (net.Listener, error) {
				calls++
				return nil, nil
			})
			if listener != nil {
				t.Fatalf("listener = %v, want nil", listener)
			}
			if err == nil {
				t.Fatal("listenHTTPWith() error = nil, want invalid-port error")
			}
			if calls != 0 {
				t.Fatalf("listen calls = %d, want 0", calls)
			}
		})
	}
}
