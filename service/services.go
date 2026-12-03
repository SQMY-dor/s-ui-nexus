package service

import (
	"encoding/json"
	"os"

	"github.com/felixbennettio/s-ui-next/database"
	"github.com/felixbennettio/s-ui-next/database/model"
	"github.com/felixbennettio/s-ui-next/util/common"

	"gorm.io/gorm"
)

type ServicesService struct{}

func (s *ServicesService) GetAll() (*[]map[string]interface{}, error) {
	db := database.GetDB()
	services := []model.Service{}
	err := db.Model(model.Service{}).Scan(&services).Error
	if err != nil {
		return nil, err
	}
	var data []map[string]interface{}
	for _, srv := range services {
		srvData := map[string]interface{}{
			"id":     srv.Id,
			"type":   srv.Type,
			"tag":    srv.Tag,
			"tls_id": srv.TlsId,
		}
		if srv.Options != nil {
			var restFields map[string]json.RawMessage
			if err := json.Unmarshal(srv.Options, &restFields); err != nil {
				return nil, err
			}
			for k, v := range restFields {
				srvData[k] = v
			}
		}

		data = append(data, srvData)
	}
	return &data, nil
}

func (s *ServicesService) GetAllConfig(db *gorm.DB) ([]json.RawMessage, error) {
	var servicesJson []json.RawMessage
	var services []*model.Service
	err := db.Model(model.Service{}).Preload("Tls").Find(&services).Error
	if err != nil {
		return nil, err
	}
	for _, srv := range services {
		srvJson, err := srv.MarshalJSON()
		if err != nil {
			return nil, err
		}
		servicesJson = append(servicesJson, srvJson)
	}
	return servicesJson, nil
}

func (s *ServicesService) Save(tx *gorm.DB, act string, data json.RawMessage) error {
	postCommit, err := s.saveWithApply(tx, act, data, true)
	if err != nil {
		return err
	}
	if postCommit != nil {
		return postCommit()
	}
	return nil
}

func (s *ServicesService) saveWithApply(tx *gorm.DB, act string, data json.RawMessage, apply bool) (func() error, error) {
	var err error
	var postCommit func() error

	switch act {
	case "new", "edit":
		var srv model.Service
		err = srv.UnmarshalJSON(data)
		if err != nil {
			return nil, err
		}
		if act == "new" {
			srv.Id = 0
		}
		if act == "edit" && srv.Id == 0 {
			return nil, common.NewError("service id is required")
		}

		if srv.TlsId > 0 {
			err = tx.Model(model.Tls{}).Where("id = ?", srv.TlsId).Find(&srv.Tls).Error
			if err != nil {
				return nil, err
			}
		}

		var oldTag string
		if act == "edit" {
			var old model.Service
			err = tx.Model(model.Service{}).Select("tag").Where("id = ?", srv.Id).First(&old).Error
			if err != nil {
				return nil, err
			}
			oldTag = old.Tag
		}

		var configData []byte
		if apply && corePtr != nil && corePtr.IsRunning() {
			configData, err = srv.MarshalJSON()
			if err != nil {
				return nil, err
			}
		}

		err = tx.Save(&srv).Error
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
					if remErr := corePtr.RemoveService(oldTag); remErr != nil && remErr != os.ErrInvalid {
						return remErr
					}
				}
				return corePtr.AddService(cfgCopy)
			}
		}
	case "del":
		var tag string
		err = json.Unmarshal(data, &tag)
		if err != nil {
			return nil, err
		}
		err = tx.Where("tag = ?", tag).Delete(model.Service{}).Error
		if err != nil {
			return nil, err
		}
		if apply && corePtr != nil && corePtr.IsRunning() {
			postCommit = func() error {
				if corePtr == nil || !corePtr.IsRunning() {
					return nil
				}
				if remErr := corePtr.RemoveService(tag); remErr != nil && remErr != os.ErrInvalid {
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

func (s *ServicesService) RestartServices(tx *gorm.DB, ids []uint) error {
	if corePtr == nil || !corePtr.IsRunning() {
		return nil
	}
	var services []*model.Service
	err := tx.Model(model.Service{}).Preload("Tls").Where("id in ?", ids).Find(&services).Error
	if err != nil {
		return err
	}
	for _, srv := range services {
		err = corePtr.RemoveService(srv.Tag)
		if err != nil && err != os.ErrInvalid {
			return err
		}
		srvConfig, err := srv.MarshalJSON()
		if err != nil {
			return err
		}
		err = corePtr.AddService(srvConfig)
		if err != nil {
			return err
		}
	}
	return nil
}
