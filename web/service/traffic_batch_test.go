package service

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/alireza0/x-ui/database"
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/xray"

	"gorm.io/gorm"
)

func initTrafficTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	if err := database.InitDB(filepath.Join(t.TempDir(), "x-ui.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.CloseDB() })
	return database.GetDB()
}

func TestAddInboundTrafficBulkChunks(t *testing.T) {
	db := initTrafficTestDB(t)
	total := trafficUpdateBatchSize + 10
	inbounds := make([]model.Inbound, 0, total)
	traffics := make([]*xray.Traffic, 0, total+1)
	for i := 0; i < total; i++ {
		tag := fmt.Sprintf("in-%03d", i)
		inbounds = append(inbounds, model.Inbound{Tag: tag, Up: 10, Down: 20, Enable: true})
		traffics = append(traffics, &xray.Traffic{IsInbound: true, Tag: tag, Up: int64(i + 1), Down: int64((i + 1) * 2)})
	}
	if err := db.CreateInBatches(inbounds, 100).Error; err != nil {
		t.Fatal(err)
	}
	traffics = append(traffics, &xray.Traffic{IsInbound: true, Tag: "missing", Up: 99, Down: 99})

	if err := new(InboundService).addInboundTraffic(db, traffics); err != nil {
		t.Fatal(err)
	}

	var first, last model.Inbound
	if err := db.Where("tag = ?", "in-000").First(&first).Error; err != nil {
		t.Fatal(err)
	}
	if first.Up != 11 || first.Down != 22 {
		t.Fatalf("first inbound = %d/%d, want 11/22", first.Up, first.Down)
	}
	lastTag := fmt.Sprintf("in-%03d", total-1)
	if err := db.Where("tag = ?", lastTag).First(&last).Error; err != nil {
		t.Fatal(err)
	}
	if last.Up != int64(10+total) || last.Down != int64(20+2*total) {
		t.Fatalf("last inbound = %d/%d, want %d/%d", last.Up, last.Down, 10+total, 20+2*total)
	}
}

func TestOutboundTrafficBulkMergesKeys(t *testing.T) {
	db := initTrafficTestDB(t)
	if err := db.Create(&model.Outbound{Tag: "out-1", Up: 5, Down: 6}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Outbound{Tag: "out-2", Up: 7, Down: 8}).Error; err != nil {
		t.Fatal(err)
	}
	err := new(OutboundService).AddTraffic([]*xray.Traffic{
		{IsInbound: false, Tag: "out-1", Up: 2, Down: 3},
		{IsInbound: false, Tag: "out-1", Up: 4, Down: 1},
		{IsInbound: false, Tag: "out-2", Up: 0, Down: 0},
		{IsInbound: true, Tag: "in-1", Up: 9, Down: 9},
	})
	if err != nil {
		t.Fatal(err)
	}
	var first, second model.Outbound
	if err := db.Where("tag = ?", "out-1").First(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("tag = ?", "out-2").First(&second).Error; err != nil {
		t.Fatal(err)
	}
	if first.Up != 11 || first.Down != 10 {
		t.Fatalf("out-1 = %d/%d, want 11/10", first.Up, first.Down)
	}
	if second.Up != 7 || second.Down != 8 {
		t.Fatalf("out-2 = %d/%d, want unchanged 7/8", second.Up, second.Down)
	}
}

func TestAddClientTrafficBulkAndExpiry(t *testing.T) {
	db := initTrafficTestDB(t)
	inbound := &model.Inbound{Tag: "in-1", Protocol: model.VLESS, Settings: `{"clients":[]}`, Enable: true}
	if err := db.Create(inbound).Error; err != nil {
		t.Fatal(err)
	}
	rows := []xray.ClientTraffic{
		{InboundId: inbound.Id, Email: "a@x", Enable: true, Up: 100, Down: 200, Total: 1000},
		{InboundId: inbound.Id, Email: "b@x", Enable: true, Up: 1, Down: 2, Total: 1000},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		return new(InboundService).addClientTraffic(tx, []*xray.ClientTraffic{
			{Email: "a@x", Up: 5, Down: 7},
			{Email: "missing@x", Up: 1, Down: 1},
		})
	})
	if err != nil {
		t.Fatal(err)
	}

	var a, b xray.ClientTraffic
	if err := db.Where("email = ?", "a@x").First(&a).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("email = ?", "b@x").First(&b).Error; err != nil {
		t.Fatal(err)
	}
	if a.Up != 105 || a.Down != 207 {
		t.Fatalf("a@x = %d/%d, want 105/207", a.Up, a.Down)
	}
	if b.Up != 1 || b.Down != 2 {
		t.Fatalf("b@x = %d/%d, want unchanged 1/2", b.Up, b.Down)
	}

	day := time.Now().Format("2006-01-02")
	var daily model.ClientTrafficDaily
	if err := db.Where("email = ? AND day = ?", "a@x", day).First(&daily).Error; err != nil {
		t.Fatal(err)
	}
	if daily.Up != 5 || daily.Down != 7 {
		t.Fatalf("daily = %d/%d, want 5/7", daily.Up, daily.Down)
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		return setClientExpiryByKey(tx, []expiryDelta{
			{key: "a@x", expiry: 12345},
			{key: "b@x", expiry: 67890},
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Where("email = ?", "a@x").First(&a).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("email = ?", "b@x").First(&b).Error; err != nil {
		t.Fatal(err)
	}
	if a.ExpiryTime != 12345 || b.ExpiryTime != 67890 {
		t.Fatalf("expiry = %d/%d, want 12345/67890", a.ExpiryTime, b.ExpiryTime)
	}
}
