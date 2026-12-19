package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

// mapCalibration holds per-map world-coordinate bounds used by the Live Map
// to project Unreal cm coordinates onto the map image.
type mapCalibration struct {
	Affine *[6]float64     `json:"affine,omitempty"`
	MapKey string      `json:"map_key"`
	MinX   float64     `json:"min_x"`
	MaxX   float64     `json:"max_x"`
	MinY   float64     `json:"min_y"`
	MaxY   float64     `json:"max_y"`
	FlipX  bool        `json:"flip_x"`
	FlipY  bool        `json:"flip_y"`
}

func initMapCalibrationSchema(db *sql.DB) error {
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS map_calibration (
			map_key   TEXT    NOT NULL,
			server_id INTEGER NOT NULL DEFAULT 0 REFERENCES servers(id) ON DELETE CASCADE,
			min_x     REAL    NOT NULL DEFAULT 0,
			max_x     REAL    NOT NULL DEFAULT 0,
			min_y     REAL    NOT NULL DEFAULT 0,
			max_y     REAL    NOT NULL DEFAULT 0,
			flip_x    INTEGER NOT NULL DEFAULT 0,
			flip_y    INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (map_key, server_id)
		)`)
	if err != nil {
		return err
	}
	var exists int
	if err := db.QueryRow("SELECT count(*) FROM pragma_table_info('map_calibration') WHERE name = 'affine'").Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		_, err = db.Exec("ALTER TABLE map_calibration ADD COLUMN affine TEXT")
	}
	return err
}

// loadMapCalibration returns the stored calibration for (serverID, mapKey).
// ok=false when no calibration has been saved yet.
func loadMapCalibration(db *sql.DB, serverID int, mapKey string) (mapCalibration, bool, error) {
	var c mapCalibration
	var flipX, flipY int
	var matrix sql.NullString
	err := db.QueryRow(`
		SELECT map_key, min_x, max_x, min_y, max_y, flip_x, flip_y, affine
		FROM map_calibration
		WHERE server_id = ? AND map_key = ?`, serverID, mapKey).
		Scan(&c.MapKey, &c.MinX, &c.MaxX, &c.MinY, &c.MaxY, &flipX, &flipY, &matrix)
	if err == sql.ErrNoRows {
		return mapCalibration{}, false, nil
	}
	if err != nil {
		return mapCalibration{}, false, fmt.Errorf("load map calibration: %w", err)
	}
	if matrix.Valid {
		if err := json.Unmarshal([]byte(matrix.String), &c.Affine); err != nil {
			return mapCalibration{}, false, err
		}
	}
	c.FlipX = flipX != 0
	c.FlipY = flipY != 0
	return c, true, nil
}

// saveMapCalibration upserts the calibration for (serverID, c.MapKey).
func saveMapCalibration(db *sql.DB, serverID int, c mapCalibration) error {
	var matrix sql.NullString
	if c.Affine != nil {
		data, err := json.Marshal(c.Affine)
		if err != nil {
			return err
		}
		matrix = sql.NullString{String: string(data), Valid: true}
	}
	flipX, flipY := 0, 0
	if c.FlipX {
		flipX = 1
	}
	if c.FlipY {
		flipY = 1
	}
	_, err := db.Exec(`
		INSERT INTO map_calibration(map_key, server_id, min_x, max_x, min_y, max_y, flip_x, flip_y, affine)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(map_key, server_id) DO UPDATE SET
			min_x = excluded.min_x, max_x = excluded.max_x,
			min_y = excluded.min_y, max_y = excluded.max_y,
			flip_x = excluded.flip_x, flip_y = excluded.flip_y, affine = excluded.affine`,
		c.MapKey, serverID, c.MinX, c.MaxX, c.MinY, c.MaxY, flipX, flipY, matrix)
	if err != nil {
		return fmt.Errorf("save map calibration: %w", err)
	}
	return nil
}

// deleteMapCalibration removes any saved calibration for (serverID, mapKey).
// It is a no-op (nil error) when no row exists, so callers can use it to reset
// a map back to its built-in default bounds.
func deleteMapCalibration(db *sql.DB, serverID int, mapKey string) error {
	_, err := db.Exec(`
		DELETE FROM map_calibration
		WHERE server_id = ? AND map_key = ?`, serverID, mapKey)
	if err != nil {
		return fmt.Errorf("delete map calibration: %w", err)
	}
	return nil
}
