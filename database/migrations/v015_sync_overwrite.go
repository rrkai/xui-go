package migrations

import (
	"github.com/alireza0/x-ui/database/model"
	"github.com/alireza0/x-ui/logger"

	"gorm.io/gorm"
)

func migrateV015SyncOverwrite(db *gorm.DB) error {
	if err := db.AutoMigrate(&model.SyncNode{}); err != nil {
		return err
	}
	if err := db.Exec("UPDATE sync_nodes SET overwrite = 0 WHERE overwrite IS NULL").Error; err != nil {
		return err
	}
	logger.Info("Sync overwrite option migration (v15)")
	return nil
}
