package service

import (
	"encoding/json"

	"github.com/felixbennettio/s-ui-next/database"
	"github.com/felixbennettio/s-ui-next/database/model"
	"github.com/felixbennettio/s-ui-next/util/common"

	"gorm.io/gorm"
)

type TlsService struct {
	InboundService
	ServicesService
}

func (s *TlsService) GetAll() ([]model.Tls, error) {
	db := database.GetDB()
	tlsConfig := []model.Tls{}
	err := db.Model(model.Tls{}).Scan(&tlsConfig).Error
	if err != nil {
		return nil, err
	}

	return tlsConfig, nil
}

func (s *TlsService) Save(tx *gorm.DB, action string, data json.RawMessage, hostname string) error {
	postCommit, err := s.saveWithApply(tx, action, data, hostname, true)
	if err != nil {
		return err
	}
	if postCommit != nil {
		return postCommit(tx)
	}
	return nil
}

func (s *TlsService) saveWithApply(tx *gorm.DB, action string, data json.RawMessage, hostname string, apply bool) (func(*gorm.DB) error, error) {
	var err error
	var postCommit func(*gorm.DB) error

	switch action {
	case "new", "edit":
		var tls model.Tls
		err = json.Unmarshal(data, &tls)
		if err != nil {
			return nil, err
		}
		if action == "new" {
			tls.Id = 0
		}
		if action == "edit" {
			if tls.Id == 0 {
				return nil, common.NewError("tls id is required")
			}
			var existing model.Tls
			if err = tx.Model(model.Tls{}).Select("id").Where("id = ?", tls.Id).First(&existing).Error; err != nil {
				return nil, err
			}
		}
		err = tx.Save(&tls).Error
		if err != nil {
			return nil, err
		}
		if action == "edit" {
			var inbounds []model.Inbound
			err = tx.Model(model.Inbound{}).Preload("Tls").Where("tls_id = ? AND node_id IS NULL", tls.Id).Find(&inbounds).Error
			if err != nil {
				return nil, err
			}
			var inboundIds []uint
			if len(inbounds) > 0 {
				err = s.ClientService.UpdateLinksByInboundChange(tx, &inbounds, hostname, "")
				if err != nil {
					return nil, err
				}
				for _, inbound := range inbounds {
					inboundIds = append(inboundIds, inbound.Id)
				}
				err = s.InboundService.UpdateOutJsons(tx, inboundIds, hostname)
				if err != nil {
					return nil, common.NewError("unable to update out_json of inbounds: ", err.Error())
				}
			}
			var serviceIds []uint
			err = tx.Model(model.Service{}).Select("id").Where("tls_id = ?", tls.Id).Scan(&serviceIds).Error
			if err != nil {
				return nil, err
			}
			if apply && (len(inboundIds) > 0 || len(serviceIds) > 0) {
				inbIDs := append([]uint(nil), inboundIds...)
				srvIDs := append([]uint(nil), serviceIds...)
				postCommit = func(db *gorm.DB) error {
					if db == nil {
						db = database.GetDB()
					}
					if len(inbIDs) > 0 {
						if err := s.InboundService.RestartInbounds(db, inbIDs); err != nil {
							return err
						}
					}
					if len(srvIDs) > 0 {
						if err := s.ServicesService.RestartServices(db, srvIDs); err != nil {
							return err
						}
					}
					return nil
				}
			}
		}
	case "del":
		var id uint
		err = json.Unmarshal(data, &id)
		if err != nil {
			return nil, err
		}
		var inboundCount int64
		err = tx.Model(model.Inbound{}).Where("tls_id = ?", id).Count(&inboundCount).Error
		if err != nil {
			return nil, err
		}
		var serviceCount int64
		err = tx.Model(model.Service{}).Where("tls_id = ?", id).Count(&serviceCount).Error
		if err != nil {
			return nil, err
		}
		if inboundCount > 0 || serviceCount > 0 {
			return nil, common.NewError("tls in use")
		}
		err = tx.Where("id = ?", id).Delete(model.Tls{}).Error
		if err != nil {
			return nil, err
		}
	default:
		return nil, common.NewErrorf("unknown action: %s", action)
	}

	return postCommit, nil
}
