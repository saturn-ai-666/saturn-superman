package history

import (
	"context"
	"net/netip"
	"time"
)

// SetDeviceTraffic saves whether agents may read a phone's network traffic
// (docs/notes/traffic-capture.md). Off removes the phone's row, and with
// it the route switch (SetDeviceTrafficRoute) and manual proxy registration.
func (s *Store) SetDeviceTraffic(ctx context.Context, deviceID string, on bool) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !on {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_manual_clients WHERE device_id = ?`, deviceID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_devices WHERE device_id = ?`, deviceID); err != nil {
			return err
		}
		return tx.Commit()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO traffic_devices (device_id, on_at) VALUES (?, ?)
		ON CONFLICT(device_id) DO NOTHING`, deviceID, ms(time.Now()))
	return err
}

// TrafficManualClient is the source address registered for one phone on one
// desktop interface. LAN contains both the interface address and subnet size.
type TrafficManualClient struct {
	LAN  netip.Prefix
	Addr netip.Addr
}

func (s *Store) SetTrafficManualClient(ctx context.Context, deviceID string, client TrafficManualClient) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO traffic_manual_clients (device_id, lan, address)
		SELECT device_id, ?, ? FROM traffic_devices WHERE device_id = ?
		ON CONFLICT(device_id) DO UPDATE SET lan = excluded.lan, address = excluded.address`, client.LAN.String(), client.Addr.String(), deviceID)
	return err
}

func (s *Store) TrafficManualClients(ctx context.Context) (map[string]TrafficManualClient, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, lan, address FROM traffic_manual_clients`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]TrafficManualClient{}
	for rows.Next() {
		var id, lan, address string
		if err := rows.Scan(&id, &lan, &address); err != nil {
			return nil, err
		}
		prefix, prefixErr := netip.ParsePrefix(lan)
		addr, addrErr := netip.ParseAddr(address)
		if prefixErr == nil && prefix.Addr().Is4() && prefix.Addr().IsPrivate() &&
			addrErr == nil && addr.Is4() && addr.IsPrivate() && addr != prefix.Addr() {
			out[id] = TrafficManualClient{LAN: prefix, Addr: addr}
		}
	}
	return out, rows.Err()
}

// SetDeviceTrafficRoute saves whether Superman points an Android phone's HTTP
// proxy at itself during tasks. It applies to phones whose traffic agents
// may read only.
func (s *Store) SetDeviceTrafficRoute(ctx context.Context, deviceID string, on bool) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v := 0
	if on {
		v = 1
	}
	_, err := s.db.ExecContext(ctx, `UPDATE traffic_devices SET route = ? WHERE device_id = ?`, v, deviceID)
	return err
}

// TrafficDevices returns the phones whose network traffic agents may
// read, and of those the ones Superman routes through itself during tasks.
func (s *Store) TrafficDevices(ctx context.Context) (on, route map[string]bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, route FROM traffic_devices`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	on, route = map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var id string
		var r int
		if err := rows.Scan(&id, &r); err != nil {
			return nil, nil, err
		}
		on[id] = true
		if r != 0 {
			route[id] = true
		}
	}
	return on, route, rows.Err()
}

// TrafficRoute is a phone whose HTTP proxy Superman set, and what to put
// back.
type TrafficRoute struct {
	DeviceID string
	Prev     string // the setting before; "" for none
	Port     int
}

// SaveTrafficRoute notes, before Superman sets a phone's HTTP proxy, what to
// put back, so that a Superman that crashed puts it back at its next start.
func (s *Store) SaveTrafficRoute(ctx context.Context, r TrafficRoute) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := s.db.ExecContext(ctx, `INSERT INTO traffic_routes (device_id, prev, port, routed_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(device_id) DO UPDATE SET prev = excluded.prev, port = excluded.port, routed_at = excluded.routed_at`,
		r.DeviceID, r.Prev, r.Port, ms(time.Now()))
	return err
}

// DeleteTrafficRoute forgets a route once its setting was put back.
func (s *Store) DeleteTrafficRoute(ctx context.Context, deviceID string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, err := s.db.ExecContext(ctx, `DELETE FROM traffic_routes WHERE device_id = ?`, deviceID)
	return err
}

// TrafficRoutes returns the routes whose settings are still to be put back.
func (s *Store) TrafficRoutes(ctx context.Context) ([]TrafficRoute, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, prev, port FROM traffic_routes ORDER BY device_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TrafficRoute
	for rows.Next() {
		var r TrafficRoute
		if err := rows.Scan(&r.DeviceID, &r.Prev, &r.Port); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetTrafficBlocklist saves the hosts Superman never decrypts or records for a
// phone, on top of its built-in list; none removes them. The list stays
// when reading the phone's traffic is turned off.
func (s *Store) SetTrafficBlocklist(ctx context.Context, deviceID string, hosts []string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM traffic_blocklist WHERE device_id = ?`, deviceID); err != nil {
		return err
	}
	for _, h := range hosts {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO traffic_blocklist (device_id, host) VALUES (?, ?)`, deviceID, h); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TrafficBlocklists returns the hosts the person blocked, by phone, in the
// order of their names.
func (s *Store) TrafficBlocklists(ctx context.Context) (map[string][]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.QueryContext(ctx, `SELECT device_id, host FROM traffic_blocklist ORDER BY device_id, host`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]string{}
	for rows.Next() {
		var id, h string
		if err := rows.Scan(&id, &h); err != nil {
			return nil, err
		}
		out[id] = append(out[id], h)
	}
	return out, rows.Err()
}
