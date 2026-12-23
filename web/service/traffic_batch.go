package service

import (
	"strings"

	"gorm.io/gorm"
)

const trafficUpdateBatchSize = 150

type trafficDelta struct {
	key  string
	up   int64
	down int64
}

type expiryDelta struct {
	key    string
	expiry int64
}

func mergeTrafficDeltas(deltas []trafficDelta) []trafficDelta {
	merged := make([]trafficDelta, 0, len(deltas))
	indexes := make(map[string]int, len(deltas))
	for _, delta := range deltas {
		if delta.up == 0 && delta.down == 0 {
			continue
		}
		if index, ok := indexes[delta.key]; ok {
			merged[index].up += delta.up
			merged[index].down += delta.down
			continue
		}
		indexes[delta.key] = len(merged)
		merged = append(merged, delta)
	}
	return merged
}

// addTrafficByKey applies all counter increments in chunks using CASE updates,
// avoiding one GORM UPDATE statement per inbound/outbound/client every 10s.
func addTrafficByKey(tx *gorm.DB, table, keyColumn string, deltas []trafficDelta) error {
	deltas = mergeTrafficDeltas(deltas)
	for i := 0; i < len(deltas); i += trafficUpdateBatchSize {
		end := i + trafficUpdateBatchSize
		if end > len(deltas) {
			end = len(deltas)
		}
		batch := deltas[i:end]
		var query strings.Builder
		args := make([]interface{}, 0, len(batch)*5)
		query.WriteString("UPDATE ")
		query.WriteString(table)
		query.WriteString(" SET up = up + CASE ")
		query.WriteString(keyColumn)
		for _, delta := range batch {
			query.WriteString(" WHEN ? THEN ?")
			args = append(args, delta.key, delta.up)
		}
		query.WriteString(" ELSE 0 END, down = down + CASE ")
		query.WriteString(keyColumn)
		for _, delta := range batch {
			query.WriteString(" WHEN ? THEN ?")
			args = append(args, delta.key, delta.down)
		}
		query.WriteString(" ELSE 0 END WHERE ")
		query.WriteString(keyColumn)
		query.WriteString(" IN (")
		for j, delta := range batch {
			if j > 0 {
				query.WriteString(", ")
			}
			query.WriteString("?")
			args = append(args, delta.key)
		}
		query.WriteString(")")
		if err := tx.Exec(query.String(), args...).Error; err != nil {
			return err
		}
	}
	return nil
}

func setClientExpiryByKey(tx *gorm.DB, updates []expiryDelta) error {
	for i := 0; i < len(updates); i += trafficUpdateBatchSize {
		end := i + trafficUpdateBatchSize
		if end > len(updates) {
			end = len(updates)
		}
		batch := updates[i:end]
		var query strings.Builder
		args := make([]interface{}, 0, len(batch)*3)
		query.WriteString("UPDATE client_traffics SET expiry_time = CASE email")
		for _, update := range batch {
			query.WriteString(" WHEN ? THEN ?")
			args = append(args, update.key, update.expiry)
		}
		query.WriteString(" ELSE expiry_time END WHERE email IN (")
		for j, update := range batch {
			if j > 0 {
				query.WriteString(", ")
			}
			query.WriteString("?")
			args = append(args, update.key)
		}
		query.WriteString(")")
		if err := tx.Exec(query.String(), args...).Error; err != nil {
			return err
		}
	}
	return nil
}
