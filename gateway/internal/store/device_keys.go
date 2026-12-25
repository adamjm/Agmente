package store

// Device signing keys (agent-builder plan 3.2, FR-72, D-161). One active ECDSA P-256 public key per
// device, enrolled by a command on the Mac and never over the socket. Revocation keeps the row, and a
// key that has a row is never enrolled again, so old signatures cannot come back to life.
// A nonce is used once per device; its row is kept well past the signed expiry (nonceRetention).

import (
	"context"
	"database/sql"
	"errors"
)

// nonceRetention is how long a used nonce is kept after its expiry. A row pruned at the expiry
// itself could be replayed by a request that read the clock a moment earlier, or after the clock was
// set back.
const nonceRetention = 30 * 24 * 60 * 60 // seconds

// schemaV19 adds the device keys, the nonces they have signed and the gateway's id (D-161). The id
// statements may run again on an existing table: the id is made once and then kept.
var schemaV19 = []string{
	`CREATE TABLE device_keys (
		spki BLOB PRIMARY KEY,
		device TEXT NOT NULL,
		created TEXT NOT NULL,
		revoked TEXT NOT NULL DEFAULT ''
	) WITHOUT ROWID`,
	`CREATE UNIQUE INDEX device_keys_active ON device_keys (device) WHERE revoked = ''`,
	`CREATE TABLE IF NOT EXISTS gateway_identity (one INTEGER PRIMARY KEY CHECK (one = 1), id TEXT NOT NULL)`,
	`INSERT OR IGNORE INTO gateway_identity (one, id) VALUES (1, lower(hex(randomblob(16))))`,
	`CREATE TABLE device_key_nonces (
		device TEXT NOT NULL,
		nonce TEXT NOT NULL,
		expires INTEGER NOT NULL,
		PRIMARY KEY (device, nonce)
	) WITHOUT ROWID`,
}

// DeviceKey is one enrolled key. SPKI is the DER SubjectPublicKeyInfo of a P-256 key. Revoked is
// the time of revocation, "" while the key is active.
type DeviceKey struct {
	Device  string
	SPKI    []byte
	Created string
	Revoked string
}

var (
	ErrNoDeviceKey      = errors.New("no device key")
	ErrDeviceKeyRevoked = errors.New("device key revoked")
	ErrDeviceKeyExists  = errors.New("device already has an active key")
	ErrNonceReused      = errors.New("nonce already used")
	ErrDeviceKeyUsed    = errors.New("this key was enrolled before")
)

// GatewayID is the random id of this gateway's database, 32 hex digits. It is part of every signed
// message.
func (s *Store) GatewayID(ctx context.Context) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, `SELECT id FROM gateway_identity WHERE one = 1`).Scan(&id)
	return id, err
}

// EnrolDeviceKey stores a key for a device. It refuses a device that has an active key
// (ErrDeviceKeyExists) and a key that was enrolled before, for any device and revoked or not
// (ErrDeviceKeyUsed).
func (s *Store) EnrolDeviceKey(ctx context.Context, device string, spki []byte, created string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var active, used int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM device_keys WHERE device = ? AND revoked = ''`, device).Scan(&active); err != nil {
		return err
	}
	if active > 0 {
		return ErrDeviceKeyExists
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_keys WHERE spki = ?`, spki).Scan(&used); err != nil {
		return err
	}
	if used > 0 {
		return ErrDeviceKeyUsed
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO device_keys (spki, device, created, revoked) VALUES (?, ?, ?, '')`, spki, device, created); err != nil {
		return err
	}
	return tx.Commit()
}

// ActiveDeviceKey returns the device's key. ErrNoDeviceKey when none was enrolled and
// ErrDeviceKeyRevoked when every key it had was revoked.
func (s *Store) ActiveDeviceKey(ctx context.Context, device string) (DeviceKey, error) {
	var k DeviceKey
	err := s.db.QueryRowContext(ctx,
		`SELECT device, spki, created, revoked FROM device_keys WHERE device = ? ORDER BY revoked <> '' LIMIT 1`, device).
		Scan(&k.Device, &k.SPKI, &k.Created, &k.Revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return DeviceKey{}, ErrNoDeviceKey
	}
	if err != nil {
		return DeviceKey{}, err
	}
	if k.Revoked != "" {
		return DeviceKey{}, ErrDeviceKeyRevoked
	}
	return k, nil
}

// RevokeDeviceKey marks the device's key revoked at when. It reports false, with no error, when the
// key was already revoked, and ErrNoDeviceKey when the device never had one.
func (s *Store) RevokeDeviceKey(ctx context.Context, device, when string) (bool, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE device_keys SET revoked = ?2 WHERE device = ?1 AND revoked = ''`, device, when)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 1 {
		return true, nil
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM device_keys WHERE device = ?`, device).Scan(&exists); err != nil {
		return false, err
	}
	if exists == 0 {
		return false, ErrNoDeviceKey
	}
	return false, nil
}

// DeviceKeys lists every key, oldest first, revoked ones included.
func (s *Store) DeviceKeys(ctx context.Context) ([]DeviceKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT device, spki, created, revoked FROM device_keys ORDER BY created, device`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeviceKey
	for rows.Next() {
		var k DeviceKey
		if err := rows.Scan(&k.Device, &k.SPKI, &k.Created, &k.Revoked); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// ConsumeDeviceNonce records that a device's key spki has signed nonce, which stays valid until
// expires (Unix seconds). In one transaction it checks that spki is still the device's active key
// (ErrDeviceKeyRevoked), so a revocation during a verification wins, and that the nonce is new
// (ErrNonceReused). Nothing is recorded on an error. Rows long past their expiry are dropped.
func (s *Store) ConsumeDeviceNonce(ctx context.Context, device string, spki []byte, nonce string, expires, now int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var active int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM device_keys WHERE device = ? AND spki = ? AND revoked = ''`, device, spki).Scan(&active); err != nil {
		return err
	}
	if active != 1 {
		return ErrDeviceKeyRevoked
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM device_key_nonces WHERE expires <= ?`, now-nonceRetention); err != nil {
		return err
	}
	var used int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM device_key_nonces WHERE device = ? AND nonce = ?`, device, nonce).Scan(&used); err != nil {
		return err
	}
	if used > 0 {
		return ErrNonceReused
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO device_key_nonces (device, nonce, expires) VALUES (?, ?, ?)`, device, nonce, expires); err != nil {
		return err
	}
	return tx.Commit()
}
