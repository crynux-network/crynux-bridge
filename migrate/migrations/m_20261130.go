package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type inferenceTaskErrorMessageForM20261130 struct {
	ErrorMessage string `gorm:"column:error_message;type:text"`
}

func (inferenceTaskErrorMessageForM20261130) TableName() string {
	return "inference_tasks"
}

func M20261130(db *gorm.DB) *gormigrate.Gormigrate {
	return gormigrate.New(db, gormigrate.DefaultOptions, []*gormigrate.Migration{{
		ID: "M20261130",
		Migrate: func(tx *gorm.DB) error {
			return tx.Migrator().AddColumn(&inferenceTaskErrorMessageForM20261130{}, "ErrorMessage")
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropColumn(&inferenceTaskErrorMessageForM20261130{}, "ErrorMessage")
		},
	}})
}
