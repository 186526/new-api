package model

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/186526/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const registrationLimit = 1000

type RegistrationImport struct {
	VersionID int               `json:"version_id"`
	ImportID  string            `json:"import_id"`
	Count     int               `json:"count"`
	CSV       string            `json:"csv"`
	Rows      []RegistrationRow `json:"rows"`
	Preview   bool              `json:"preview"`
}
type RegistrationPreview struct {
	BatchID       int               `json:"batch_id"`
	Errors        map[int]string    `json:"errors"`
	Count         int               `json:"count"`
	Wallet        string            `json:"wallet"`
	FinalGroup    string            `json:"final_group"`
	Subscriptions int               `json:"subscriptions"`
	Accounts      []PreRegistration `json:"accounts"`
}

func (input *RegistrationImport) parse() error {
	if input.CSV != "" {
		reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(input.CSV, "\ufeff")))
		header, err := reader.Read()
		if err != nil || !slices.Equal(header, []string{"name", "external_id", "email", "key", "display_name", "note"}) {
			return ErrInvitation
		}
		for {
			row, err := reader.Read()
			if err == io.EOF {
				break
			}
			if err != nil || len(input.Rows) >= registrationLimit {
				return ErrInvitation
			}
			input.Rows = append(input.Rows, RegistrationRow{Name: row[0], ExternalID: row[1], Email: row[2], Key: row[3], DisplayName: row[4], Note: row[5]})
		}
	} else if len(input.Rows) == 0 && input.Count > 0 && input.Count <= registrationLimit {
		input.Rows = make([]RegistrationRow, input.Count)
	}
	if len(input.Rows) == 0 || len(input.Rows) > registrationLimit {
		return ErrInvitation
	}
	return nil
}

func (input *RegistrationImport) validate(preview *RegistrationPreview) error {
	seen := map[string]int{}
	for index := range input.Rows {
		row := &input.Rows[index]
		row.Email = NormalizeEmail(row.Email)
		row.Key = strings.TrimSpace(row.Key)
		row.ExternalID = strings.TrimSpace(row.ExternalID)
		number := index + 1
		if utf8.RuneCountInString(row.DisplayName) > 20 || len(row.ExternalID) > 100 || len(row.Note) > 255 || len(row.Name) > 100 || len(row.Key) > 255 {
			preview.Errors[number] = "length"
		}
		for field, value := range map[string]string{"email": row.Email, "external_id": row.ExternalID, "key": row.Key} {
			if value == "" {
				continue
			}
			key := field + ":" + value
			if first, ok := seen[key]; ok {
				preview.Errors[first] = field
				preview.Errors[number] = field
			}
			seen[key] = number
		}
		if row.Email != "" {
			if len(row.Email) > 50 || common.Validate.Var(row.Email, "email") != nil {
				preview.Errors[number] = "email"
				continue
			}
			available, err := IsEmailAvailable(row.Email, 0)
			if err != nil {
				return err
			}
			if !available {
				preview.Errors[number] = "email"
			}
		}
	}
	return nil
}
func invitationDigest(value string) string { return authFlowTokenHash("invite:" + value) }
func placeholder() string                  { return "_" + common.GetUUID()[:19] }
func (input RegistrationImport) Import(actor int) (*RegistrationPreview, error) {
	if err := input.parse(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(input.Rows)
	if err != nil {
		return nil, err
	}
	digest := invitationDigest(fmt.Sprintf("batch:%d:%d:%s", actor, input.VersionID, raw))
	count := len(input.Rows)
	preview := RegistrationPreview{Count: count, Errors: map[int]string{}}
	var existing PreRegistrationBatch
	if !input.Preview {
		if strings.TrimSpace(input.ImportID) == "" || len(input.ImportID) > 80 {
			return nil, ErrInvitation
		}
		result := DB.Where("import_id = ?", input.ImportID).Limit(1).Find(&existing)
		if result.Error != nil {
			return nil, result.Error
		}
		if existing.ID != 0 && existing.Digest != digest {
			return nil, ErrInvitation
		}
		if existing.ID != 0 {
			if err := preview.load(existing.ID); err != nil {
				return nil, err
			}
			if len(preview.Accounts) == count {
				var version AccountTemplateVersion
				if err := DB.First(&version, existing.VersionID).Error; err != nil {
					return nil, err
				}
				preview.entitlements(&version)
				return &preview, nil
			}
		}
	}
	version, err := activeTemplate(DB, input.VersionID)
	if err != nil {
		return nil, err
	}
	preview.entitlements(version)
	if err := input.validate(&preview); err != nil {
		return nil, err
	}
	if input.Preview || len(preview.Errors) > 0 {
		return &preview, nil
	}
	batch := PreRegistrationBatch{ImportID: input.ImportID, ActorID: actor, Digest: digest, Count: count, VersionID: input.VersionID}
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&batch).Error; err != nil {
		return nil, err
	}
	for offset := 0; offset < count; offset += 100 {
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := lockForUpdate(tx).Where("import_id = ? AND digest = ?", input.ImportID, digest).First(&existing).Error; err != nil {
				return err
			}
			return input.createRows(tx, existing.ID, offset)
		})
		if err != nil {
			return nil, err
		}
	}
	return &preview, preview.load(existing.ID)
}

func (preview *RegistrationPreview) entitlements(version *AccountTemplateVersion) {
	preview.Wallet = fmt.Sprint(uint64(preview.Count) * uint64(version.Policy.Quota))
	preview.FinalGroup = version.FinalGroup
	preview.Subscriptions = preview.Count * len(version.Policy.PlanIDs)
}

func (preview *RegistrationPreview) load(batchID int) error {
	preview.BatchID = batchID
	return DB.Where("batch_id = ?", batchID).Order(clause.OrderByColumn{Column: clause.Column{Name: "row_number"}}).Find(&preview.Accounts).Error
}
func (input RegistrationImport) createRows(tx *gorm.DB, batchID, offset int) error {
	var completed int64
	if err := tx.Model(&PreRegistration{}).Where(&PreRegistration{BatchID: batchID, RowNumber: offset + 1}).Count(&completed).Error; err != nil || completed > 0 {
		return err
	}
	for index := offset; index < min(len(input.Rows), offset+100); index++ {
		row := input.Rows[index]
		user := User{Username: placeholder(), Status: common.UserStatusPendingActivation, AffCode: common.GetUUID(), DisplayName: row.DisplayName}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		record := PreRegistration{BatchID: batchID, UserID: user.Id, RowNumber: index + 1, VersionID: input.VersionID, RegistrationRow: row}
		if row.Key != "" {
			record.KeyHash = invitationDigest("key:" + row.Key)
		}
		if err := tx.Create(&record).Error; err != nil {
			return err
		}
	}
	return nil
}
