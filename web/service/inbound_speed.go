package service

import (
	"sort"
	"sync"
	"time"

	"github.com/alireza0/x-ui/database"
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/xray"
)

const inboundSpeedStaleAfter = 15 * time.Second

type InboundSpeedItem struct {
	Tag    string `json:"tag"`
	Remark string `json:"remark"`
	Port   int    `json:"port"`
	Up     int64  `json:"up"`
	Down   int64  `json:"down"`
	Total  int64  `json:"total"`
}

type inboundCounter struct {
	Up   int64
	Down int64
}

var (
	xrayStatsMu            sync.Mutex
	inboundSpeedBaseline   = map[string]inboundCounter{}
	inboundSpeedBaselineAt time.Time
)

func resetInboundSpeedBaselineLocked(now time.Time) {
	inboundSpeedBaseline = map[string]inboundCounter{}
	inboundSpeedBaselineAt = now
}

func computeInboundSpeeds(prev, cur map[string]inboundCounter, dt time.Duration) map[string]inboundCounter {
	speeds := make(map[string]inboundCounter, len(cur))
	seconds := dt.Seconds()
	if seconds <= 0 {
		return speeds
	}
	for tag, current := range cur {
		previous := prev[tag]
		upDelta := current.Up - previous.Up
		if upDelta < 0 {
			upDelta = current.Up
		}
		downDelta := current.Down - previous.Down
		if downDelta < 0 {
			downDelta = current.Down
		}
		speeds[tag] = inboundCounter{
			Up:   int64(float64(upDelta)/seconds + 0.5),
			Down: int64(float64(downDelta)/seconds + 0.5),
		}
	}
	return speeds
}

func topInboundSpeeds(inbounds []model.Inbound, speeds map[string]inboundCounter, limit int) []InboundSpeedItem {
	items := make([]InboundSpeedItem, 0, len(speeds))
	for _, inbound := range inbounds {
		if inbound.Tag == "" {
			continue
		}
		speed, ok := speeds[inbound.Tag]
		if !ok {
			continue
		}
		total := speed.Up + speed.Down
		if total <= 0 {
			continue
		}
		items = append(items, InboundSpeedItem{
			Tag:    inbound.Tag,
			Remark: inbound.Remark,
			Port:   inbound.Port,
			Up:     speed.Up,
			Down:   speed.Down,
			Total:  total,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Total != items[j].Total {
			return items[i].Total > items[j].Total
		}
		if items[i].Port != items[j].Port {
			return items[i].Port < items[j].Port
		}
		return items[i].Tag < items[j].Tag
	})
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	return items
}

func sampleInboundSpeeds() (map[string]inboundCounter, error) {
	xrayStatsMu.Lock()
	defer xrayStatsMu.Unlock()

	api := &xray.XrayAPI{}
	if err := api.Init(p.GetAPIAddr()); err != nil {
		return nil, err
	}
	defer api.Close()

	stats, err := api.GetInboundTraffic(false)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	cur := make(map[string]inboundCounter, len(stats))
	for tag, traffic := range stats {
		cur[tag] = inboundCounter{Up: traffic.Up, Down: traffic.Down}
	}
	dt := now.Sub(inboundSpeedBaselineAt)
	var speeds map[string]inboundCounter
	if inboundSpeedBaselineAt.IsZero() || dt <= 0 || dt > inboundSpeedStaleAfter {
		speeds = map[string]inboundCounter{}
	} else {
		speeds = computeInboundSpeeds(inboundSpeedBaseline, cur, dt)
	}
	inboundSpeedBaseline = cur
	inboundSpeedBaselineAt = now
	return speeds, nil
}

func (s *XrayService) GetInboundSpeeds(limit int) ([]InboundSpeedItem, error) {
	if limit <= 0 {
		limit = 15
	}
	if !s.IsXrayRunning() {
		return []InboundSpeedItem{}, nil
	}
	speeds, err := sampleInboundSpeeds()
	if err != nil {
		return []InboundSpeedItem{}, err
	}
	var inbounds []model.Inbound
	if err := database.GetDB().Model(&model.Inbound{}).Select("tag", "remark", "port").Find(&inbounds).Error; err != nil {
		return []InboundSpeedItem{}, err
	}
	return topInboundSpeeds(inbounds, speeds, limit), nil
}
