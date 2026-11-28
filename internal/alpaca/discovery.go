package alpaca

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"sync/atomic"
)

const DiscoveryProbePrefix = "alpacadiscovery1"

// DiscoveryServer responds to ASCOM Alpaca UDP broadcast/multicast discovery packets on port 32227.
type DiscoveryServer struct {
	conn       net.PacketConn
	alpacaPort atomic.Int32
	hits       atomic.Uint64
	closeOnce  sync.Once
	wg         sync.WaitGroup
}

type discoveryResponse struct {
	AlpacaPort int `json:"AlpacaPort"`
}

func StartDiscovery(ctx context.Context, listenAddr string, alpacaHTTPPort int) (*DiscoveryServer, error) {
	lc := net.ListenConfig{}
	conn, err := lc.ListenPacket(ctx, "udp4", listenAddr)
	if err != nil {
		return nil, err
	}
	ds := &DiscoveryServer{
		conn: conn,
	}
	ds.alpacaPort.Store(int32(alpacaHTTPPort))
	ds.wg.Add(1)
	go ds.serve(ctx)
	return ds, nil
}

func (d *DiscoveryServer) SetAlpacaPort(port int) {
	d.alpacaPort.Store(int32(port))
}

func (d *DiscoveryServer) LocalAddr() net.Addr {
	return d.conn.LocalAddr()
}

func (d *DiscoveryServer) DiscoveryHits() uint64 {
	return d.hits.Load()
}

func (d *DiscoveryServer) serve(ctx context.Context) {
	defer d.wg.Done()
	go func() {
		<-ctx.Done()
		d.Close()
	}()

	var buf [512]byte
	prefix := []byte(DiscoveryProbePrefix)
	for {
		n, addr, err := d.conn.ReadFrom(buf[:])
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if n < len(prefix) || !bytes.Equal(buf[:len(prefix)], prefix) {
			continue
		}
		port := int(d.alpacaPort.Load())
		if port <= 0 {
			continue
		}
		d.hits.Add(1)
		payload, err := json.Marshal(discoveryResponse{AlpacaPort: port})
		if err != nil {
			continue
		}
		_, _ = d.conn.WriteTo(payload, addr)
	}
}

func (d *DiscoveryServer) Close() {
	d.closeOnce.Do(func() {
		_ = d.conn.Close()
	})
	d.wg.Wait()
}
