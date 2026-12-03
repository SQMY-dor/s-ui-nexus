package service

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/felixbennettio/s-ui-next/database"
	"github.com/felixbennettio/s-ui-next/database/model"
	"github.com/felixbennettio/s-ui-next/logger"
	"github.com/felixbennettio/s-ui-next/util/common"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

type UserService struct{}

const (
	MaxTokenExpiryDays       int64 = 3650
	MaxTokenDescriptionRunes       = 128
	hashedTokenPrefix              = "sha256:"
)

type pendingTOTPEntry struct {
	Secret string
	Expiry time.Time
}

var (
	pendingTOTP       sync.Map
	recoveryCodeMu    sync.Mutex
	totpReplayMu      sync.Mutex
	lastUsedTOTPStep  = map[uint]int64{}
	dummyPasswordHash = func() string {
		value, err := bcrypt.GenerateFromPassword([]byte("s-ui-next-invalid-password"), bcrypt.DefaultCost)
		if err != nil {
			panic("unable to initialize password verifier: " + err.Error())
		}
		return string(value)
	}()
)

func HashAPIToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hashedTokenPrefix + hex.EncodeToString(sum[:])
}

func VerifyAPIToken(stored, candidate string) bool {
	if stored == "" || candidate == "" {
		return false
	}
	if strings.HasPrefix(stored, hashedTokenPrefix) {
		wanted := HashAPIToken(candidate)
		return len(stored) == len(wanted) && subtle.ConstantTimeCompare([]byte(stored), []byte(wanted)) == 1
	}
	// Backward compatibility for legacy plaintext rows using constant-time digest comparison.
	storedSum := sha256.Sum256([]byte(stored))
	candSum := sha256.Sum256([]byte(candidate))
	return subtle.ConstantTimeCompare(storedSum[:], candSum[:]) == 1
}

func hashPassword(password string) (string, error) {
	value, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(value), err
}

func verifyPassword(stored, password string) bool {
	if strings.HasPrefix(stored, "$2a$") || strings.HasPrefix(stored, "$2b$") || strings.HasPrefix(stored, "$2y$") {
		return bcrypt.CompareHashAndPassword([]byte(stored), []byte(password)) == nil
	}
	matched := subtle.ConstantTimeCompare([]byte(stored), []byte(password)) == 1
	_ = bcrypt.CompareHashAndPassword([]byte(dummyPasswordHash), []byte(password))
	return matched
}

func (s *UserService) GetFirstUser() (*model.User, error) {
	db := database.GetDB()

	user := &model.User{}
	err := db.Model(model.User{}).
		First(user).
		Error
	if err != nil {
		return nil, err
	}
	return user, nil
}

// UpdateFirstUser changes the first administrator's credentials. An empty
// username keeps the current username and an empty password keeps the
// current password hash, so `sui admin -password X` rotates only the
// password. Both values are required only when no administrator exists yet.
func (s *UserService) UpdateFirstUser(username string, password string) error {
	if username == "" && password == "" {
		return common.NewError("username and password can not both be empty")
	}
	db := database.GetDB()
	user := &model.User{}
	err := db.Model(model.User{}).First(user).Error
	if database.IsNotFound(err) {
		if username == "" {
			return common.NewError("username can not be empty")
		} else if password == "" {
			return common.NewError("password can not be empty")
		}
		hashed, hashErr := hashPassword(password)
		if hashErr != nil {
			return hashErr
		}
		user.Username = username
		user.Password = hashed
		return db.Model(model.User{}).Create(user).Error
	} else if err != nil {
		return err
	}
	if username != "" {
		user.Username = username
	}
	if password != "" {
		hashed, err := hashPassword(password)
		if err != nil {
			return err
		}
		user.Password = hashed
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(user).Error; err != nil {
			return err
		}
		// Revoke existing API tokens whenever admin credentials are updated.
		return tx.Where("user_id = ?", user.Id).Delete(&model.Tokens{}).Error
	})
}

func (s *UserService) ResetFirstUserMFA() error {
	db := database.GetDB()
	user := &model.User{}
	if err := db.Model(model.User{}).First(user).Error; err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.User{}).Where("id = ?", user.Id).Updates(map[string]interface{}{
			"totp_secret":    "",
			"totp_enabled":   false,
			"recovery_codes": json.RawMessage("[]"),
		}).Error; err != nil {
			return err
		}
		return tx.Where("user_id = ?", user.Id).Delete(&model.PasskeyCredential{}).Error
	})
}

func (s *UserService) Login(username string, password string, remoteIP string) (string, error) {
	user, err := s.CheckPassword(username, password, remoteIP)
	if err != nil {
		return "", err
	}
	s.RecordLogin(user.Username, remoteIP)
	return user.Username, nil
}

func (s *UserService) CheckUser(username string, password string, remoteIP string) *model.User {
	user, _ := s.CheckPassword(username, password, remoteIP)
	return user
}

func (s *UserService) CheckPassword(username string, password string, remoteIP string) (*model.User, error) {
	db := database.GetDB()

	user := &model.User{}
	err := db.Model(model.User{}).
		Where("username = ?", username).
		First(user).
		Error
	if database.IsNotFound(err) {
		_ = verifyPassword(dummyPasswordHash, password)
		logger.Warning("failed login attempt for unknown user from IP: ", remoteIP)
		return nil, common.NewError("wrong user or password")
	} else if err != nil {
		logger.Warning("check user err:", err, " IP: ", remoteIP)
		return nil, err
	}
	if !verifyPassword(user.Password, password) {
		logger.Warning("failed login attempt for user ", username, " from IP: ", remoteIP)
		return nil, common.NewError("wrong user or password")
	}
	if !strings.HasPrefix(user.Password, "$2") {
		if hashed, hashErr := hashPassword(password); hashErr == nil {
			db.Model(model.User{}).Where("id = ?", user.Id).Update("password", hashed)
			user.Password = hashed
		}
	}

	return user, nil
}

func (s *UserService) RecordLogin(username, remoteIP string) {
	lastLoginTxt := time.Now().Format("2006-01-02 15:04:05") + " " + remoteIP
	err := database.GetDB().Model(model.User{}).
		Where("username = ?", username).
		Update("last_logins", &lastLoginTxt).Error
	if err != nil {
		logger.Warning("unable to log login data", err)
	}
}

func (s *UserService) GetUsers() (*[]model.User, error) {
	var users []model.User
	db := database.GetDB()
	err := db.Model(model.User{}).Select("id,username,last_logins,totp_enabled").Scan(&users).Error
	if err != nil {
		return nil, err
	}
	return &users, nil
}

func (s *UserService) ChangePass(id string, oldPass string, newUser string, newPass string) error {
	newUser = strings.TrimSpace(newUser)
	if newUser == "" || newPass == "" {
		return common.NewError("new username and password are required")
	}
	db := database.GetDB()
	user := &model.User{}
	err := db.Model(model.User{}).Where("id = ?", id).First(user).Error
	if err != nil || database.IsNotFound(err) {
		return err
	}
	if !verifyPassword(user.Password, oldPass) {
		return common.NewError("wrong current password")
	}
	hashed, err := hashPassword(newPass)
	if err != nil {
		return err
	}
	user.Username = newUser
	user.Password = hashed
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(user).Error; err != nil {
			return err
		}
		// Revoke existing API tokens when credentials rotate.
		return tx.Where("user_id = ?", user.Id).Delete(&model.Tokens{}).Error
	})
}

func (s *UserService) BeginTOTP(username, issuer string) (map[string]string, error) {
	if issuer == "" {
		issuer = "S-UI Next"
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: issuer, AccountName: username})
	if err != nil {
		return nil, err
	}
	pendingTOTP.Store(username, pendingTOTPEntry{Secret: key.Secret(), Expiry: time.Now().Add(10 * time.Minute)})
	return map[string]string{"secret": key.Secret(), "uri": key.URL()}, nil
}

func recoveryHash(code string) string {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return hex.EncodeToString(sum[:])
}

func (s *UserService) EnableTOTP(username, code string) ([]string, error) {
	raw, ok := pendingTOTP.Load(username)
	if !ok {
		return nil, common.NewError("TOTP enrollment expired")
	}
	pending := raw.(pendingTOTPEntry)
	if time.Now().After(pending.Expiry) || !totp.Validate(strings.TrimSpace(code), pending.Secret) {
		return nil, common.NewError("invalid TOTP code")
	}
	codes := make([]string, 10)
	hashes := make([]string, 10)
	for i := range codes {
		codes[i] = strings.ToUpper(common.Random(10))
		hashes[i] = recoveryHash(codes[i])
	}
	encoded, _ := json.Marshal(hashes)
	err := database.GetDB().Model(&model.User{}).Where("username = ?", username).Updates(map[string]interface{}{
		"totp_secret": pending.Secret, "totp_enabled": true, "recovery_codes": encoded,
	}).Error
	if err == nil {
		pendingTOTP.Delete(username)
	}
	return codes, err
}

func validateTOTPWithReplayProtection(userID uint, code, secret string) bool {
	now := time.Now().UTC()
	baseStep := now.Unix() / 30
	opts := totp.ValidateOpts{
		Period:    30,
		Skew:      0,
		Digits:    otp.DigitsSix,
		Algorithm: otp.AlgorithmSHA1,
	}
	for _, offset := range []int64{-1, 0, 1} {
		step := baseStep + offset
		t := time.Unix(step*30, 0).UTC()
		ok, err := totp.ValidateCustom(code, secret, t, opts)
		if err == nil && ok {
			totpReplayMu.Lock()
			lastStep, seen := lastUsedTOTPStep[userID]
			if seen && step <= lastStep {
				totpReplayMu.Unlock()
				return false
			}
			lastUsedTOTPStep[userID] = step
			totpReplayMu.Unlock()
			return true
		}
	}
	return false
}

func (s *UserService) VerifySecondFactor(user *model.User, code string) bool {
	code = strings.TrimSpace(code)
	if !user.TOTPEnabled {
		return true
	}
	if validateTOTPWithReplayProtection(user.Id, code, user.TOTPSecret) {
		return true
	}
	recoveryCodeMu.Lock()
	defer recoveryCodeMu.Unlock()
	if err := database.GetDB().Where("id = ?", user.Id).First(user).Error; err != nil {
		return false
	}
	var hashes []string
	if json.Unmarshal(user.RecoveryCodes, &hashes) != nil {
		return false
	}
	wanted := recoveryHash(code)
	for index, hash := range hashes {
		if len(hash) == len(wanted) && subtle.ConstantTimeCompare([]byte(hash), []byte(wanted)) == 1 {
			hashes = append(hashes[:index], hashes[index+1:]...)
			encoded, err := json.Marshal(hashes)
			if err != nil {
				return false
			}
			return database.GetDB().Model(&model.User{}).Where("id = ?", user.Id).Update("recovery_codes", encoded).Error == nil
		}
	}
	return false
}

func (s *UserService) DisableTOTP(username, password, code, remoteIP string) error {
	user, err := s.CheckPassword(username, password, remoteIP)
	if err != nil {
		return err
	}
	if !s.VerifySecondFactor(user, code) {
		return common.NewError("invalid TOTP or recovery code")
	}
	return database.GetDB().Model(&model.User{}).Where("id = ?", user.Id).Updates(map[string]interface{}{
		"totp_secret": "", "totp_enabled": false, "recovery_codes": json.RawMessage("[]"),
	}).Error
}

func (s *UserService) LoadTokens() ([]byte, error) {
	db := database.GetDB()
	var tokens []model.Tokens
	err := db.Model(model.Tokens{}).Preload("User").Where("expiry = 0 or expiry > ?", time.Now().Unix()).Find(&tokens).Error
	if err != nil {
		return nil, err
	}
	var result []map[string]interface{}
	for _, t := range tokens {
		if t.User == nil {
			continue
		}
		result = append(result, map[string]interface{}{
			"token":    t.Token,
			"expiry":   t.Expiry,
			"username": t.User.Username,
		})
	}
	jsonResult, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return nil, err
	}
	return jsonResult, nil
}

func (s *UserService) GetUserTokens(username string) (*[]model.Tokens, error) {
	db := database.GetDB()
	var token []model.Tokens
	err := db.Model(model.Tokens{}).Select("id,desc,'****' as token,expiry,user_id").Where("user_id = (select id from users where username = ?)", username).Find(&token).Error
	if err != nil && !database.IsNotFound(err) {
		logger.Warning("load user tokens failed: ", err)
		return nil, err
	}
	return &token, nil
}

func (s *UserService) AddToken(username string, expiry int64, desc string) (string, error) {
	username = strings.TrimSpace(username)
	desc = strings.TrimSpace(desc)
	if username == "" {
		return "", common.NewError("username can not be empty")
	}
	if err := ValidateTokenOptions(expiry, desc); err != nil {
		return "", err
	}
	db := database.GetDB()
	var user model.User
	if err := db.Model(model.User{}).Select("id").Where("username = ?", username).First(&user).Error; err != nil {
		return "", err
	}
	if expiry > 0 {
		expiry = expiry*86400 + time.Now().Unix()
	}
	rawToken := common.Random(32)
	token := &model.Tokens{
		Token:  HashAPIToken(rawToken),
		Desc:   desc,
		Expiry: expiry,
		UserId: user.Id,
	}
	err := db.Create(token).Error
	if err != nil {
		return "", err
	}
	return rawToken, nil
}

func ValidateTokenOptions(expiryDays int64, description string) error {
	if expiryDays < 0 || expiryDays > MaxTokenExpiryDays {
		return common.NewErrorf("expiryDays must be between 0 and %d", MaxTokenExpiryDays)
	}
	if len([]rune(strings.TrimSpace(description))) > MaxTokenDescriptionRunes {
		return common.NewErrorf("token description must be at most %d characters", MaxTokenDescriptionRunes)
	}
	return nil
}

func (s *UserService) DeleteToken(id string) error {
	db := database.GetDB()
	return db.Model(model.Tokens{}).Where("id = ?", id).Delete(&model.Tokens{}).Error
}

// DeleteUserToken prevents one administrator token from deleting another
// administrator's token by guessing its numeric id.
func (s *UserService) DeleteUserToken(username string, id string) error {
	db := database.GetDB()
	return db.Model(model.Tokens{}).
		Where("id = ? AND user_id = (SELECT id FROM users WHERE username = ?)", id, username).
		Delete(&model.Tokens{}).Error
}

func (s *UserService) DeleteTokenValue(username string, token string) error {
	db := database.GetDB()
	return db.Model(model.Tokens{}).
		Where("(token = ? OR token = ?) AND user_id = (SELECT id FROM users WHERE username = ?)", token, HashAPIToken(token), username).
		Delete(&model.Tokens{}).Error
}
