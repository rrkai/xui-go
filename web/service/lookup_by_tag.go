package service

import (
	"github.com/alireza0/x-ui/database"
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/util/common"
)

func (s *InboundService) GetInboundByTag(tag string) (*model.Inbound, error) {
	inbound := &model.Inbound{}
	err := database.GetDB().Model(model.Inbound{}).Where("tag = ?", tag).First(inbound).Error
	if database.IsNotFound(err) {
		return nil, common.NewError("inbound not found:", tag)
	}
	return inbound, err
}

func (s *InboundService) GetInboundsByPort(port int) ([]*model.Inbound, error) {
	var inbounds []*model.Inbound
	err := database.GetDB().Model(model.Inbound{}).Where("port = ?", port).Order("id asc").Find(&inbounds).Error
	return inbounds, err
}

func (s *InboundService) DelInboundByTag(tag string) (int, bool, error) {
	inbound, err := s.GetInboundByTag(tag)
	if err != nil {
		return 0, false, err
	}
	needRestart, err := s.DelInbound(inbound.Id)
	return inbound.Id, needRestart, err
}

// DelInboundsByPort deletes every inbound on port (one per listen address).
func (s *InboundService) DelInboundsByPort(port int) ([]int, bool, error) {
	inbounds, err := s.GetInboundsByPort(port)
	if err != nil {
		return nil, false, err
	}
	if len(inbounds) == 0 {
		return nil, false, common.NewError("inbound not found on port:", port)
	}
	ids := make([]int, 0, len(inbounds))
	needRestart := false
	for _, inbound := range inbounds {
		restart, err := s.DelInbound(inbound.Id)
		needRestart = needRestart || restart
		if err != nil {
			return ids, needRestart, err
		}
		ids = append(ids, inbound.Id)
	}
	return ids, needRestart, nil
}

func (s *OutboundService) GetOutboundByTag(tag string) (*model.Outbound, error) {
	outbound := &model.Outbound{}
	err := database.GetDB().Model(model.Outbound{}).Where("tag = ?", tag).First(outbound).Error
	if database.IsNotFound(err) {
		return nil, common.NewError("outbound not found:", tag)
	}
	return outbound, err
}

func (s *OutboundService) DelOutboundByTag(tag string) (int, bool, error) {
	outbound, err := s.GetOutboundByTag(tag)
	if err != nil {
		return 0, false, err
	}
	needRestart, err := s.DelOutbound(outbound.Id)
	return outbound.Id, needRestart, err
}
