package service

import (
	"encoding/json"
	"os"
	"strings"

	"github.com/felixbennettio/s-ui-next/database"
	"github.com/felixbennettio/s-ui-next/database/model"
	"github.com/felixbennettio/s-ui-next/util/common"

	"gorm.io/gorm"
)

type OutboundService struct{}

func (o *OutboundService) GetAll() (*[]map[string]interface{}, error) {
	db := database.GetDB()
	outbounds := []*model.Outbound{}
	err := db.Model(model.Outbound{}).Scan(&outbounds).Error
	if err != nil {
		return nil, err
	}
	var data []map[string]interface{}
	for _, outbound := range outbounds {
		outData := map[string]interface{}{
			"id":   outbound.Id,
			"type": outbound.Type,
			"tag":  outbound.Tag,
		}
		if outbound.Options != nil {
			var restFields map[string]json.RawMessage
			if err := json.Unmarshal(outbound.Options, &restFields); err != nil {
				return nil, err
			}
			for k, v := range restFields {
				outData[k] = v
			}
		}
		data = append(data, outData)
	}
	return &data, nil
}

func (o *OutboundService) GetAllConfig(db *gorm.DB) ([]json.RawMessage, error) {
	var outboundsJson []json.RawMessage
	var outbounds []*model.Outbound
	err := db.Model(model.Outbound{}).Scan(&outbounds).Error
	if err != nil {
		return nil, err
	}
	for _, outbound := range outbounds {
		outboundJson, err := outbound.MarshalJSON()
		if err != nil {
			return nil, err
		}
		outboundsJson = append(outboundsJson, outboundJson)
	}
	return outboundsJson, nil
}

func (s *OutboundService) Save(tx *gorm.DB, act string, data json.RawMessage) error {
	postCommit, err := s.saveWithApply(tx, act, data, true)
	if err != nil {
		return err
	}
	if postCommit != nil {
		return postCommit()
	}
	return nil
}

func (s *OutboundService) saveWithApply(tx *gorm.DB, act string, data json.RawMessage, apply bool) (func() error, error) {
	var err error
	var postCommit func() error

	switch act {
	case "new", "edit":
		var outbound model.Outbound
		err = outbound.UnmarshalJSON(data)
		if err != nil {
			return nil, err
		}
		if act == "new" {
			outbound.Id = 0
		}
		if act == "edit" && outbound.Id == 0 {
			return nil, common.NewError("outbound id is required")
		}
		outbound.Tag = strings.TrimSpace(outbound.Tag)
		if err = ensureEgressTagAvailable(tx, "outbound", outbound.Id, outbound.Tag); err != nil {
			return nil, err
		}

		var oldTag string
		if act == "edit" {
			var old model.Outbound
			err = tx.Model(model.Outbound{}).Select("tag").Where("id = ?", outbound.Id).First(&old).Error
			if err != nil {
				return nil, err
			}
			oldTag = old.Tag
		}

		var configData []byte
		if apply && corePtr != nil && corePtr.IsRunning() {
			configData, err = outbound.MarshalJSON()
			if err != nil {
				return nil, err
			}
		}

		err = tx.Save(&outbound).Error
		if err != nil {
			return nil, err
		}

		if apply && corePtr != nil && corePtr.IsRunning() {
			cfgCopy := configData
			postCommit = func() error {
				if corePtr == nil || !corePtr.IsRunning() {
					return nil
				}
				if act == "edit" && oldTag != "" {
					if remErr := corePtr.RemoveOutbound(oldTag); remErr != nil && remErr != os.ErrInvalid {
						return remErr
					}
				}
				return corePtr.AddOutbound(cfgCopy)
			}
		}
	case "del":
		var tag string
		err = json.Unmarshal(data, &tag)
		if err != nil {
			return nil, err
		}
		err = tx.Where("tag = ?", tag).Delete(model.Outbound{}).Error
		if err != nil {
			return nil, err
		}
		if apply && corePtr != nil && corePtr.IsRunning() {
			postCommit = func() error {
				if corePtr == nil || !corePtr.IsRunning() {
					return nil
				}
				if remErr := corePtr.RemoveOutbound(tag); remErr != nil && remErr != os.ErrInvalid {
					return remErr
				}
				return nil
			}
		}
	default:
		return nil, common.NewErrorf("unknown action: %s", act)
	}
	return postCommit, nil
}
