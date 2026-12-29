package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alireza0/x-ui/database"
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/xray"

	"gorm.io/gorm"
)

func createTrafficDailiesInbounds(t *testing.T, db *gorm.DB, ids ...int) {
	t.Helper()
	for _, id := range ids {
		inbound := &model.Inbound{
			Id:             id,
			Tag:            fmt.Sprintf("traffic-dailies-in-%d", id),
			Port:           20000 + id,
			Protocol:       model.VLESS,
			Settings:       `{"clients":[]}`,
			StreamSettings: "{}",
			Enable:         true,
		}
		if err := db.Create(inbound).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func setTrafficDailiesSetting(t *testing.T, key string, value string) {
	t.Helper()
	db := database.GetDB()
	if err := db.Where("key = ?", key).Delete(&model.Setting{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Setting{Key: key, Value: value}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestGetTrafficDailiesValidation(t *testing.T) {
	initTrafficTestDB(t)
	svc := &ServerService{}
	for _, days := range []int{0, -1, 101} {
		if _, err := svc.GetTrafficDailies(days); err == nil {
			t.Fatalf("days=%d should fail", days)
		} else if !strings.Contains(err.Error(), "days") {
			t.Fatalf("days=%d error should mention days: %v", days, err)
		}
	}
}

func TestGetTrafficDailiesAggregatesAndBoundaries(t *testing.T) {
	db := initTrafficTestDB(t)
	timezone := "Asia/Hong_Kong"
	location, err := time.LoadLocation(timezone)
	if err != nil {
		t.Fatal(err)
	}
	// 17:00 UTC is already the next day in Hong Kong, so today must be 2026-12-30.
	now := time.Date(2026, 12, 29, 17, 0, 0, 0, time.UTC)
	today := "2026-12-30"
	yesterday := "2026-12-29"
	from100 := time.Date(2026, 12, 30, 0, 0, 0, 0, location).AddDate(0, 0, -100).Format("2006-01-02")
	tooOld := time.Date(2026, 12, 30, 0, 0, 0, 0, location).AddDate(0, 0, -101).Format("2006-01-02")

	createTrafficDailiesInbounds(t, db, 5383, 42)
	traffics := []xray.ClientTraffic{
		{InboundId: 5383, Email: "shared-a@test", Enable: true},
		{InboundId: 5383, Email: "shared-b@test", Enable: true},
		{InboundId: 42, Email: "other@test", Enable: true},
	}
	if err := db.Create(&traffics).Error; err != nil {
		t.Fatal(err)
	}
	dailies := []model.ClientTrafficDaily{
		{Email: "shared-a@test", Day: yesterday, Up: 100, Down: 10},
		{Email: "shared-b@test", Day: yesterday, Up: 200, Down: 20},
		{Email: "other@test", Day: yesterday, Up: 7, Down: 3},
		{Email: "shared-a@test", Day: today, Up: 999, Down: 999},
		{Email: "shared-a@test", Day: tooOld, Up: 1, Down: 1},
		{Email: "shared-a@test", Day: from100, Up: 5, Down: 6},
		{Email: "ghost@test", Day: yesterday, Up: 500, Down: 500},
	}
	if err := db.Create(&dailies).Error; err != nil {
		t.Fatal(err)
	}

	result, err := getTrafficDailiesAt(db, 1, now, timezone, location)
	if err != nil {
		t.Fatal(err)
	}
	if result.Timezone != timezone || result.From != yesterday || result.To != yesterday || result.Days != 1 {
		t.Fatalf("unexpected metadata: %+v", result)
	}
	want1 := []TrafficDailyRow{
		{InboundId: 42, Day: yesterday, Up: 7, Down: 3},
		{InboundId: 5383, Day: yesterday, Up: 300, Down: 30},
	}
	if len(result.Rows) != len(want1) {
		t.Fatalf("rows = %+v, want %+v", result.Rows, want1)
	}
	for i := range want1 {
		if result.Rows[i] != want1[i] {
			t.Fatalf("row %d = %+v, want %+v", i, result.Rows[i], want1[i])
		}
	}

	result100, err := getTrafficDailiesAt(db, 100, now, timezone, location)
	if err != nil {
		t.Fatal(err)
	}
	if result100.From != from100 || result100.To != yesterday {
		t.Fatalf("100-day range = %s..%s, want %s..%s", result100.From, result100.To, from100, yesterday)
	}
	foundFrom100 := false
	for _, row := range result100.Rows {
		if row.Day == today || row.Day == tooOld {
			t.Fatalf("row outside completed range returned: %+v", row)
		}
		if row.InboundId == 5383 && row.Day == from100 && row.Up == 5 && row.Down == 6 {
			foundFrom100 = true
		}
	}
	if !foundFrom100 {
		t.Fatalf("from boundary row missing: %+v", result100.Rows)
	}

	encoded, err := json.Marshal(result100)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"shared-a@test", "shared-b@test", "other@test", "ghost@test", "email"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("response contains sensitive value %q: %s", secret, encoded)
		}
	}
}

func TestGetTrafficDailiesEmptyRows(t *testing.T) {
	db := initTrafficTestDB(t)
	location := time.UTC
	result, err := getTrafficDailiesAt(db, 1, time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC), "UTC", location)
	if err != nil {
		t.Fatal(err)
	}
	if result.Rows == nil || len(result.Rows) != 0 {
		t.Fatalf("rows should be empty non-nil slice: %#v", result.Rows)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"rows":[]`) {
		t.Fatalf("empty rows must encode as []: %s", encoded)
	}
}

func TestGetTrafficDailiesUsesPanelTimezone(t *testing.T) {
	db := initTrafficTestDB(t)
	setTrafficDailiesSetting(t, "timeLocation", "Asia/Hong_Kong")
	location, err := time.LoadLocation("Asia/Hong_Kong")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().In(location)
	today := now.Format("2006-01-02")
	yesterday := now.AddDate(0, 0, -1).Format("2006-01-02")
	createTrafficDailiesInbounds(t, db, 9)
	if err := db.Create(&xray.ClientTraffic{InboundId: 9, Email: "tz@test", Enable: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&[]model.ClientTrafficDaily{
		{Email: "tz@test", Day: today, Up: 1, Down: 2},
		{Email: "tz@test", Day: yesterday, Up: 3, Down: 4},
	}).Error; err != nil {
		t.Fatal(err)
	}

	result, err := (&ServerService{}).GetTrafficDailies(TrafficDailiesDefaultDays)
	if err != nil {
		t.Fatal(err)
	}
	if result.Timezone != "Asia/Hong_Kong" || result.Days != 90 || result.To != yesterday {
		t.Fatalf("unexpected result metadata: %+v", result)
	}
	wantFrom := now.AddDate(0, 0, -90).Format("2006-01-02")
	if result.From != wantFrom {
		t.Fatalf("from = %s, want %s", result.From, wantFrom)
	}
	if len(result.Rows) != 1 || result.Rows[0].Day != yesterday || result.Rows[0].Up != 3 || result.Rows[0].Down != 4 {
		t.Fatalf("unexpected rows (today must be excluded): %+v", result.Rows)
	}
}

func TestGetTrafficDailiesMissingTimezoneUsesServiceTimezone(t *testing.T) {
	initTrafficTestDB(t)
	original := time.Local
	time.Local = time.UTC
	defer func() { time.Local = original }()

	result, err := (&ServerService{}).GetTrafficDailies(1)
	if err != nil {
		t.Fatal(err)
	}
	if result.Timezone != "UTC" {
		t.Fatalf("timezone = %q, want service timezone UTC", result.Timezone)
	}
	now := time.Now().UTC()
	if result.To != now.AddDate(0, 0, -1).Format("2006-01-02") || result.From != result.To {
		t.Fatalf("unexpected range: %+v", result)
	}
}

func TestGetTrafficDailiesQueryFailure(t *testing.T) {
	db := initTrafficTestDB(t)
	setTrafficDailiesSetting(t, "timeLocation", "UTC")
	if err := db.Migrator().DropTable(&model.ClientTrafficDaily{}); err != nil {
		t.Fatal(err)
	}
	if _, err := (&ServerService{}).GetTrafficDailies(1); err == nil {
		t.Fatal("query failure should return an error")
	}
}
