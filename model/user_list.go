package model

import (
	"errors"
	"strconv"
	"strings"

	"github.com/186526/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var userSortColumns = map[string]string{
	"id":            "id",
	"username":      "username",
	"quota":         "quota",
	"group":         "group",
	"created_at":    "created_at",
	"last_login_at": "last_login_at",
}

type UserSortOptions struct {
	SortBy    string
	SortOrder string
}

func NewUserSortOptions(sortBy string, sortOrder string) UserSortOptions {
	normalizedSortBy := strings.ToLower(strings.TrimSpace(sortBy))
	normalizedSortOrder := strings.ToLower(strings.TrimSpace(sortOrder))
	if _, ok := userSortColumns[normalizedSortBy]; !ok {
		normalizedSortBy = "id"
		normalizedSortOrder = "desc"
	} else if normalizedSortOrder != "asc" {
		normalizedSortOrder = "desc"
	}

	return UserSortOptions{
		SortBy:    normalizedSortBy,
		SortOrder: normalizedSortOrder,
	}
}

func (options UserSortOptions) Apply(query *gorm.DB) *gorm.DB {
	columnName, ok := userSortColumns[options.SortBy]
	if !ok {
		columnName = "id"
	}
	q := query.Order(clause.OrderByColumn{
		Column: clause.Column{Name: columnName},
		Desc:   options.SortOrder != "asc",
	})
	if columnName != "id" {
		q = q.Order(clause.OrderByColumn{
			Column: clause.Column{Name: "id"},
			Desc:   true,
		})
	}
	return q
}

func resolveUserSortOptions(sortOptions []UserSortOptions) UserSortOptions {
	if len(sortOptions) == 0 {
		return NewUserSortOptions("", "")
	}
	return sortOptions[0]
}

// CheckUserExistOrDeleted check if user exist or deleted, if not exist, return false, nil, if deleted or exist, return true, nil
func CheckUserExistOrDeleted(username string, email string) (bool, error) {
	var user User

	// err := DB.Unscoped().First(&user, "username = ? or email = ?", username, email).Error
	// check email if empty
	var err error
	email = NormalizeEmail(email)
	if email == "" {
		err = DB.Unscoped().First(&user, "username = ?", username).Error
	} else {
		err = DB.Unscoped().First(&user, "username = ? or LOWER(email) = ?", username, email).Error
	}
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// not exist, return false, nil
			return false, nil
		}
		// other error, return false, err
		return false, err
	}
	// exist, return true, nil
	return true, nil
}

func GetAllUsers(pageInfo *common.PageInfo, sortOptions ...UserSortOptions) (users []*User, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// Get total count within transaction
	err = tx.Unscoped().Model(&User{}).Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated users within same transaction
	order := resolveUserSortOptions(sortOptions)
	err = order.Apply(tx.Unscoped()).Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Omit("password", "access_token").Find(&users).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return users, total, nil
}

type UserSearch struct {
	Keyword     string `form:"keyword"`
	Group       string `form:"group"`
	Role        *int   `form:"role"`
	Status      *int   `form:"status"`
	TemplateID  int    `form:"template_id" binding:"min=0"`
	BatchID     int    `form:"batch_id" binding:"min=0"`
	ClaimStatus string `form:"claim_status" binding:"omitempty,oneof=unclaimed pending claimed"`
}

func (filters UserSearch) invitationScope(query *gorm.DB) *gorm.DB {
	if filters.TemplateID == 0 && filters.BatchID == 0 && filters.ClaimStatus == "" {
		return query
	}
	database := query.Session(&gorm.Session{NewDB: true})
	roster := database.Model(&PreRegistration{}).Select("user_id")
	applications := database.Model(&InvitationApplication{}).Select("user_id").Where("status IN ?", []string{"pending", "approved"})
	if filters.TemplateID > 0 {
		versions := database.Model(&AccountTemplateVersion{}).Select("id").Where("template_id = ?", filters.TemplateID)
		roster = roster.Where("version_id IN (?)", versions)
		applications = applications.Where("version_id IN (?)", versions)
	}
	if filters.BatchID > 0 {
		query = query.Where("id IN (?)", roster.Where("batch_id = ?", filters.BatchID))
	} else if filters.TemplateID > 0 {
		query = query.Where("(id IN (?) OR id IN (?))", roster, applications)
	}
	switch filters.ClaimStatus {
	case "unclaimed":
		return query.Where("id IN (?) AND status = ? AND deleted_at IS NULL", roster, common.UserStatusPendingActivation)
	case "pending":
		return query.Where("status = ? AND deleted_at IS NULL", common.UserStatusPendingApproval)
	case "claimed":
		return query.Where("id IN (?)", database.Model(&AccountEntitlementGrant{}).Select("user_id"))
	}
	return query
}

func (filters UserSearch) Search(startIdx, num int, order UserSortOptions) ([]*User, int64, error) {
	var users []*User
	var total int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		query := filters.invitationScope(tx.Unscoped().Model(&User{}))
		pattern := "%" + filters.Keyword + "%"
		condition := "username LIKE ? OR email LIKE ? OR display_name LIKE ?"
		args := []any{pattern, pattern, pattern}
		if id, err := strconv.Atoi(filters.Keyword); err == nil {
			condition = "id = ? OR " + condition
			args = append([]any{id}, args...)
		}
		query = query.Where("("+condition+")", args...)
		if filters.Group != "" {
			query = query.Where(commonGroupCol+" = ?", filters.Group)
		}
		if filters.Role != nil {
			query = query.Where("role = ?", *filters.Role)
		}
		if filters.Status != nil {
			if *filters.Status == -1 {
				query = query.Where("deleted_at IS NOT NULL")
			} else {
				query = query.Where("deleted_at IS NULL AND status = ?", *filters.Status)
			}
		}
		if err := query.Count(&total).Error; err != nil {
			return err
		}
		return order.Apply(query.Omit("password", "access_token")).Limit(num).Offset(startIdx).Find(&users).Error
	})
	return users, total, err
}

func SearchUsers(keyword string, group string, role *int, status *int, startIdx int, num int, sortOptions ...UserSortOptions) ([]*User, int64, error) {
	return (UserSearch{Keyword: keyword, Group: group, Role: role, Status: status}).Search(startIdx, num, resolveUserSortOptions(sortOptions))
}
