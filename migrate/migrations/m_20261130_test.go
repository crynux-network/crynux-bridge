package migrations

import (
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type legacyInferenceTask20261130 struct {
	ID          uint `gorm:"primaryKey"`
	AbortReason uint8
	TaskError   uint8
}

func (legacyInferenceTask20261130) TableName() string {
	return "inference_tasks"
}

func TestM20261130AddsErrorMessageColumn(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&legacyInferenceTask20261130{}); err != nil {
		t.Fatal(err)
	}
	migration := M20261130(db)
	if err := migration.Migrate(); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasColumn(&inferenceTaskErrorMessageForM20261130{}, "ErrorMessage") {
		t.Fatal("expected inference_tasks.error_message column to exist")
	}
	if err := migration.RollbackLast(); err != nil {
		t.Fatal(err)
	}
	if db.Migrator().HasColumn(&inferenceTaskErrorMessageForM20261130{}, "ErrorMessage") {
		t.Fatal("expected inference_tasks.error_message column to be dropped")
	}
}
