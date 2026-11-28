package handlers

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"rmbl/internal/crypto"
	"rmbl/internal/models"
	"rmbl/internal/services/apitoken"
	"rmbl/internal/services/email"
	"rmbl/internal/services/logger"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/session"
	"github.com/markbates/goth"
	"github.com/markbates/goth/providers/github"
	"github.com/markbates/goth/providers/gitlab"
	"github.com/shareed2k/goth_fiber"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

var Store *session.Store

// validatePassword checks if a password meets security requirements
func validatePassword(password string) error {
	if len(password) < 12 {
		return fmt.Errorf("password must be at least 12 characters long")
	}
	if !regexp.MustCompile(`[A-Z]`).MatchString(password) {
		return fmt.Errorf("password must contain at least one uppercase letter")
	}
	if !regexp.MustCompile(`[a-z]`).MatchString(password) {
		return fmt.Errorf("password must contain at least one lowercase letter")
	}
	if !regexp.MustCompile(`[0-9]`).MatchString(password) {
		return fmt.Errorf("password must contain at least one number")
	}
	if !regexp.MustCompile(`[!@#$%^&*()_+\-=\[\]{};':"\\|,.<>\/?]`).MatchString(password) {
		return fmt.Errorf("password must contain at least one special character")
	}
	return nil
}

func InitSession() {
	Store = session.New(session.Config{
		KeyLookup:      "cookie:" + SessionCookieName,
		Expiration:     24 * time.Hour,
		CookieSecure:   os.Getenv("ENV") == "production", // Only send over HTTPS in production
		CookieHTTPOnly: true,                             // Prevent XSS access to cookies
		CookieSameSite: "Lax",                            // Lax allows OAuth redirects while still protecting POST/PUT/DELETE
		CookiePath:     "/",
	})

	// Configure goth_fiber to use the same session store
	goth_fiber.SessionStore = Store

	// Initialize OAuth Providers
	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:3000"
	}

	goth.UseProviders(
		github.New(os.Getenv("GITHUB_KEY"), os.Getenv("GITHUB_SECRET"), baseURL+"/auth/github/callback", "public_repo", "user:email"),
		gitlab.New(os.Getenv("GITLAB_KEY"), os.Getenv("GITLAB_SECRET"), baseURL+"/auth/gitlab/callback", "read_api", "read_user"),
	)
}

func BeginAuth(c *fiber.Ctx) error {
	return goth_fiber.BeginAuthHandler(c)
}

// errOAuthEmailCollision is returned by processOAuthUserDB when the OAuth
// provider's email already belongs to a local account that has no provider
// linkage. Callers should surface a clear error to the user rather than
// silently linking or creating a duplicate.
var errOAuthEmailCollision = errors.New("existing account")

// processOAuthUserDB resolves a goth.User against the database and returns the
// models.User that should be logged in.
//
// Rules (hardened against account-takeover via unverified OAuth email):
//  1. If a user row already has (provider, providerID) matching gothUser, log
//     in as that user (token refreshed). No further lookups.
//  2. If no row matches by (provider, providerID), check for an email
//     collision with ANY existing account (local or already linked to a
//     different provider). Reject with errOAuthEmailCollision — we cannot
//     trust the OAuth email as a verified identity for GitHub/GitLab (goth
//     v1.82.0 exposes no verified-email flag for either provider). This also
//     prevents a generic 500 that would otherwise surface from the email
//     uniqueIndex on Create.
//  3. Otherwise create a brand-new user with Provider/ProviderID set.
//
// EmailVerified on new OAuth accounts is left as false (default). The email
// field is populated from the OAuth provider but cannot be trusted as
// verified for GitHub/GitLab. A future task may add a separate verification
// step for OAuth-created accounts.
//
// It takes the handle so the callback handler can pass a request-bound one.
func processOAuthUserDB(tx *gorm.DB, gothUser goth.User) (models.User, error) {
	// Encrypt token; use empty string on failure so the rest can proceed.
	encryptedToken, _ := crypto.EncryptToken(gothUser.AccessToken)

	// Step 1: look up by provider + providerID (the safe, stable identifier).
	var user models.User
	result := tx.Where("provider = ? AND provider_id = ?", gothUser.Provider, gothUser.UserID).First(&user)
	if result.Error == nil {
		// Already linked — refresh the access token and return.
		user.AccessToken = encryptedToken
		tx.Save(&user)
		return user, nil
	}

	if !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		// Real DB error — do not fall through into account creation.
		return models.User{}, fmt.Errorf("database error looking up oauth user: %w", result.Error)
	}

	// Step 2: check for an email collision with ANY existing account.
	// At this point we already know there is no (provider, providerID) match,
	// so any account sharing this email — whether local-only or already linked
	// to a different provider — is a collision we must refuse. The email column
	// has a uniqueIndex, so a Create would fail with a generic DB error anyway;
	// this converts that ugly 500 into the existing clear errOAuthEmailCollision
	// flash + /login redirect.
	if gothUser.Email != "" {
		var collision models.User
		collResult := tx.Where("email = ?", gothUser.Email).First(&collision)
		if collResult.Error == nil {
			// An existing local account owns this email. Reject silently linking
			// without verified proof of ownership.
			return models.User{}, fmt.Errorf(
				"%w with this email already exists. Please log in with your existing account, then link %s from your account settings",
				errOAuthEmailCollision,
				gothUser.Provider,
			)
		}
		if !errors.Is(collResult.Error, gorm.ErrRecordNotFound) {
			return models.User{}, fmt.Errorf("database error checking email collision: %w", collResult.Error)
		}
	}

	// Step 3: create a brand-new user.
	username := gothUser.NickName
	if username == "" {
		username = gothUser.Name
	}

	username, err := availableOAuthUsername(tx, username)
	if err != nil {
		return models.User{}, err
	}

	newUser := models.User{
		Username:    username,
		Email:       gothUser.Email,
		Name:        gothUser.Name,
		AvatarURL:   gothUser.AvatarURL,
		Provider:    gothUser.Provider,
		ProviderID:  gothUser.UserID,
		AccessToken: encryptedToken,
		// EmailVerified intentionally left false: GitHub and GitLab do not
		// expose a verified-email flag in goth v1.82.0, so we cannot assert
		// that the email address is confirmed. A future link-from-settings
		// flow will handle verified linkage.
	}
	if err := tx.Create(&newUser).Error; err != nil {
		return models.User{}, fmt.Errorf("failed to create oauth user: %w", err)
	}
	return newUser, nil
}

func AuthCallback(c *fiber.Ctx) error {
	gothUser, err := goth_fiber.CompleteUserAuth(c)
	if err != nil {
		SetFlash(c, "error", "Authentication failed: "+err.Error())
		return c.Redirect("/login")
	}

	user, err := processOAuthUserDB(reqDB(c), gothUser)
	if err != nil {
		if errors.Is(err, errOAuthEmailCollision) {
			SetFlash(c, "error", "An account with this email already exists. Please log in with your existing account, then link "+gothUser.Provider+" from your account settings.")
			return c.Redirect("/login")
		}
		SetFlash(c, "error", "Failed to process OAuth login.")
		return c.Redirect("/login")
	}

	// Set Session
	sess, err := Store.Get(c)
	if err == nil {
		if err := sess.Regenerate(); err != nil {
			return c.Status(fiber.StatusInternalServerError).SendString("Failed to regenerate session")
		}
		sess.Set("user_id", user.ID)
		sess.Set("session_created_at", time.Now().Unix())
		sess.Set("flash_type", "success")
		sess.Set("flash_message", "Successfully logged in via "+gothUser.Provider)
		if err := sess.Save(); err != nil {
			return c.Status(fiber.StatusInternalServerError).SendString("Failed to save session")
		}
	}

	AuditLog(c, "auth.oauth_login", "user", user.ID, user.Username, map[string]any{
		"provider": gothUser.Provider,
	})

	return c.Redirect("/")
}

func GetLogin(c *fiber.Ctx) error {
	return c.Render("login", BaseContext(c), "layouts/main")
}

// MaxFailedLoginAttempts before account lockout
const MaxFailedLoginAttempts = 5

// AccountLockDuration is how long an account is locked after too many failed attempts
const AccountLockDuration = 15 * time.Minute

func PostLogin(c *fiber.Ctx) error {
	type LoginInput struct {
		Email    string `form:"email"`
		Password string `form:"password"` // #nosec G117 -- form binding struct, not serialized to JSON
	}
	var input LoginInput
	if err := c.BodyParser(&input); err != nil {
		return c.Status(fiber.StatusBadRequest).SendString("Invalid input")
	}

	// Dummy hash for timing attack prevention - same cost as real hashes
	dummyHash := "$2a$10$dummyHashForTimingAttackPreventionXXXXXXXXXXXXXXXXXXXXX"

	var user models.User
	result := reqDB(c).Where("email = ?", input.Email).First(&user)
	if result.Error != nil {
		// Always perform bcrypt comparison to prevent timing-based username enumeration
		// Result intentionally ignored - we only need to consume the same time as a real comparison
		_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(input.Password))
		AuditLog(c, "auth.login_failed", "user", 0, input.Email, nil)
		return c.Status(fiber.StatusUnauthorized).SendString("Invalid email or password")
	}

	// Check if account is locked
	if user.LockedUntil.After(time.Now()) {
		remainingTime := time.Until(user.LockedUntil).Round(time.Minute)
		AuditLog(c, "auth.login_blocked", "user", user.ID, user.Username, map[string]any{
			"reason": "account_locked",
		})
		return c.Status(fiber.StatusTooManyRequests).SendString(
			fmt.Sprintf("Account temporarily locked due to too many failed attempts. Try again in %d minutes.", int(remainingTime.Minutes())+1))
	}

	err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(input.Password))
	if err != nil {
		// Increment failed attempts
		user.FailedLoginAttempts++

		// Lock account if threshold reached
		if user.FailedLoginAttempts >= MaxFailedLoginAttempts {
			user.LockedUntil = time.Now().Add(AccountLockDuration)
			AuditLog(c, "auth.account_locked", "user", user.ID, user.Username, map[string]any{
				"failed_attempts": user.FailedLoginAttempts,
				"locked_until":    user.LockedUntil,
			})
		}

		reqDB(c).Save(&user)
		AuditLog(c, "auth.login_failed", "user", user.ID, user.Username, map[string]any{
			"failed_attempts": user.FailedLoginAttempts,
		})
		return c.Status(fiber.StatusUnauthorized).SendString("Invalid email or password")
	}

	// Reset failed attempts on successful login
	if user.FailedLoginAttempts > 0 {
		user.FailedLoginAttempts = 0
		user.LockedUntil = time.Time{}
		reqDB(c).Save(&user)
	}

	// Set Session
	sess, err := Store.Get(c)
	if err != nil {
		return err
	}
	if err := sess.Regenerate(); err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to regenerate session")
	}
	sess.Set("user_id", user.ID)
	sess.Set("session_created_at", time.Now().Unix())
	sess.Set("flash_type", "success")
	sess.Set("flash_message", "Welcome back, "+user.Name+"!")
	if err := sess.Save(); err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to save session")
	}

	AuditLog(c, "auth.login", "user", user.ID, user.Username, nil)

	// Redirect to home
	c.Set("HX-Redirect", "/")
	return c.SendStatus(fiber.StatusOK)
}

func GetSignup(c *fiber.Ctx) error {
	return c.Render("signup", BaseContext(c), "layouts/main")
}

func PostSignup(c *fiber.Ctx) error {
	type SignupInput struct {
		Username string `form:"username"`
		Name     string `form:"name"`
		Email    string `form:"email"`
		Password string `form:"password"` // #nosec G117 -- form binding struct, not serialized to JSON
	}
	var input SignupInput
	if err := c.BodyParser(&input); err != nil {
		return c.Status(fiber.StatusBadRequest).SendString("Invalid input")
	}

	// Validate password strength
	if err := validatePassword(input.Password); err != nil {
		return c.Status(fiber.StatusBadRequest).SendString(err.Error())
	}

	if IsReservedName(input.Username) {
		return c.Status(fiber.StatusBadRequest).SendString("This name is reserved")
	}

	// Check if email exists
	var existingUser models.User
	if err := reqDB(c).Where("email = ?", input.Email).First(&existingUser).Error; err == nil {
		return c.Status(fiber.StatusBadRequest).SendString("Username or Email already registered")
	}

	// Usernames and organisation names share one case-insensitive namespace
	taken, err := nameTaken(reqDB(c), input.Username, 0, 0)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Database error")
	}
	if taken {
		return c.Status(fiber.StatusBadRequest).SendString("Username or Email already registered")
	}

	// Hash Password
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Could not hash password")
	}

	// Generate email verification token
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to generate verification token")
	}
	verificationToken := hex.EncodeToString(b)

	// Hash token before storing
	hashedToken := sha256.Sum256([]byte(verificationToken))

	user := models.User{
		Username:                 input.Username,
		Name:                     input.Name,
		Email:                    input.Email,
		PasswordHash:             string(hashedPassword),
		EmailVerified:            false,
		VerificationToken:        hex.EncodeToString(hashedToken[:]),
		VerificationTokenExpires: time.Now().Add(24 * time.Hour),
	}

	if err := reqDB(c).Create(&user).Error; err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Could not create user")
	}

	AuditLog(c, "auth.signup", "user", user.ID, user.Username, nil)

	// Send verification email
	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:3000"
	}
	verificationLink := fmt.Sprintf("%s/verify-email?token=%s", baseURL, verificationToken)

	if err := email.SendVerificationEmail(user.Email, verificationLink); err != nil {
		// Log error but don't fail signup
		logger.FromContext(c.UserContext()).Error("email.verification_send_failed", logger.Err(err), slog.Uint64("user_id", uint64(user.ID)))
	}

	// Auto login
	sess, err := Store.Get(c)
	if err != nil {
		return err
	}
	if err := sess.Regenerate(); err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to regenerate session")
	}
	sess.Set("user_id", user.ID)
	sess.Set("session_created_at", time.Now().Unix())
	if err := sess.Save(); err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to save session")
	}

	SetFlash(c, "success", "Welcome to RMBL! Please check your email to verify your account.")

	c.Set("HX-Redirect", "/")
	return c.SendStatus(fiber.StatusOK)
}

func Logout(c *fiber.Ctx) error {
	// Get user info before destroying session for audit log
	var userID uint
	var username string
	if c.Locals("UserID") != nil {
		userID = c.Locals("UserID").(uint)
		if user, ok := c.Locals("User").(models.User); ok {
			username = user.Username
		}
	}

	sess, err := Store.Get(c)
	if err != nil {
		return err
	}
	if err := sess.Destroy(); err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to destroy session")
	}

	AuditLogNoContext("auth.logout", userID, username, "user", userID, username, nil)

	SetFlash(c, "success", "You have been logged out.")

	return c.Redirect("/")
}

func GetForgotPassword(c *fiber.Ctx) error {
	return c.Render("forgot_password", BaseContext(c), "layouts/main")
}

func PostForgotPassword(c *fiber.Ctx) error {
	emailAddr := c.FormValue("email")

	// Always log reset request (for monitoring)
	AuditLog(c, "auth.password_reset_requested", "user", 0, emailAddr, nil)

	var user models.User
	if err := reqDB(c).Where("email = ?", emailAddr).First(&user).Error; err != nil {
		// Return success even if user not found (prevent email enumeration)
		// User decision: "Unknown email requests show same success message"
		SetFlash(c, "success", "If an account exists, we sent a reset link.")
		c.Set("HX-Redirect", "/login")
		return c.SendStatus(fiber.StatusOK)
	}

	// Prevent password reset for OAuth-only accounts
	if user.Provider != "" && user.PasswordHash == "" {
		return c.Status(fiber.StatusBadRequest).SendString("This account is linked to " + user.Provider + ". Please sign in using your social account.")
	}

	// Invalidate all previous tokens for this user (user decision)
	reqDB(c).Model(&models.User{}).
		Where("id = ?", user.ID).
		Updates(map[string]any{
			"reset_token":         "",
			"reset_token_expires": time.Time{},
			"reset_token_used_at": nil,
		})

	// Generate Token
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to generate reset token")
	}
	token := hex.EncodeToString(b)

	// Hash token before storing (security: prevent token theft from database)
	hashedToken := sha256.Sum256([]byte(token))
	user.ResetToken = hex.EncodeToString(hashedToken[:])
	user.ResetTokenExpires = time.Now().Add(1 * time.Hour)
	user.ResetTokenUsedAt = nil // Ensure it's marked as unused
	reqDB(c).Save(&user)

	// Send Email
	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:3000"
	}
	resetLink := fmt.Sprintf("%s/reset-password?token=%s", baseURL, token)

	if err := email.SendResetEmail(user.Email, resetLink); err != nil {
		logger.FromContext(c.UserContext()).Error("email.reset_send_failed", logger.Err(err), slog.Uint64("user_id", uint64(user.ID)))
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to send reset email. Please try again later.")
	}

	AuditLog(c, "auth.password_reset_token_sent", "user", user.ID, user.Username, nil)

	SetFlash(c, "success", "If an account exists, we sent a reset link.")
	c.Set("HX-Redirect", "/login")
	return c.SendStatus(fiber.StatusOK)
}

func GetResetPassword(c *fiber.Ctx) error {
	token := c.Query("token")

	// Hash the token to compare with stored hash
	hashedToken := sha256.Sum256([]byte(token))
	hashedTokenStr := hex.EncodeToString(hashedToken[:])

	// Query includes single-use check: reset_token_used_at IS NULL
	var user models.User
	if err := reqDB(c).Where(
		"reset_token = ? AND reset_token_expires > ? AND reset_token_used_at IS NULL",
		hashedTokenStr, time.Now(),
	).First(&user).Error; err != nil {
		// Generic error message (user decision: prevent enumeration)
		SetFlash(c, "error", "This link is no longer valid. Request a new one.")
		return c.Redirect("/forgot-password")
	}

	return c.Render("reset_password", MergeContext(BaseContext(c), fiber.Map{
		"Token": token,
	}), "layouts/main")
}

// errResetLinkUsed reports that the reset link was used, expired or replaced
// between the lookup and the conditional update that consumes it.
var errResetLinkUsed = errors.New("reset link no longer valid")

func PostResetPassword(c *fiber.Ctx) error {
	token := c.FormValue("token")
	password := c.FormValue("password")

	// Validate password strength
	if err := validatePassword(password); err != nil {
		return c.Status(fiber.StatusBadRequest).SendString(err.Error())
	}

	// Hash the token to compare with stored hash
	hashedToken := sha256.Sum256([]byte(token))
	hashedTokenStr := hex.EncodeToString(hashedToken[:])

	// Query includes single-use check: reset_token_used_at IS NULL
	// Note: SQL comparison of hashed tokens is acceptable - see objective security note
	var user models.User
	if err := reqDB(c).Where(
		"reset_token = ? AND reset_token_expires > ? AND reset_token_used_at IS NULL",
		hashedTokenStr, time.Now(),
	).First(&user).Error; err != nil {
		// Log the failure (internal detail, not returned to client)
		AuditLog(c, "auth.password_reset_failed", "user", 0, "", map[string]any{
			"reason": "invalid_expired_or_used_token",
		})
		// Generic error message (user decision: prevent enumeration)
		return c.Status(fiber.StatusBadRequest).SendString("This link is no longer valid. Request a new one.")
	}

	// Hash before the transaction so the row lock is held only briefly.
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Could not hash password")
	}

	// Mark the link used, change the password and revoke the user's API tokens
	// in one transaction. The conditional UPDATE is the single-use guard: a
	// concurrent reset with the same link waits on the row lock, re-checks the
	// condition and affects no row. PasswordChangedAt invalidates web sessions;
	// tokens need explicit revocation.
	var revoked int64
	now := time.Now()
	err = reqDB(c).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&models.User{}).Where(
			"id = ? AND reset_token = ? AND reset_token_used_at IS NULL AND reset_token_expires > ?",
			user.ID, hashedTokenStr, now,
		).Update("reset_token_used_at", now)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return errResetLinkUsed
		}
		// Save writes every column, so carry the used marker set above.
		user.ResetTokenUsedAt = &now
		user.PasswordHash = string(hashedPassword)
		user.PasswordChangedAt = time.Now()
		user.ResetToken = "" // Clear token
		if err := tx.Save(&user).Error; err != nil {
			return err
		}
		n, err := apitoken.New(tx).RevokeAllForUser(user.ID)
		if err != nil {
			return err
		}
		revoked = n
		return nil
	})
	if errors.Is(err, errResetLinkUsed) {
		AuditLog(c, "auth.password_reset_failed", "user", 0, "", map[string]any{
			"reason": "invalid_expired_or_used_token",
		})
		return c.Status(fiber.StatusBadRequest).SendString("This link is no longer valid. Request a new one.")
	}
	if err != nil {
		logger.FromContext(c.UserContext()).Error("auth.reset_save_failed",
			logger.Err(err), slog.Uint64("user_id", uint64(user.ID)))
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to process request")
	}

	AuditLog(c, "auth.password_reset_completed", "user", user.ID, user.Username, nil)

	msg := "Your password has been reset. Please log in."
	if revoked > 0 {
		AuditLog(c, "token.revoke_all", "user", user.ID, user.Username, map[string]any{
			"count": revoked, "reason": "password_reset",
		})
		noun := "API tokens were"
		if revoked == 1 {
			noun = "API token was"
		}
		msg = fmt.Sprintf("Your password has been reset and %d %s revoked. Please log in.", revoked, noun)
	}
	SetFlash(c, "success", msg)
	c.Set("HX-Redirect", "/login")
	return c.SendStatus(fiber.StatusOK)
}

// GetVerifyEmail handles email verification via token
func GetVerifyEmail(c *fiber.Ctx) error {
	token := c.Query("token")
	if token == "" {
		SetFlash(c, "error", "Invalid verification token.")
		return c.Redirect("/")
	}

	// Hash the token to compare with stored hash
	hashedToken := sha256.Sum256([]byte(token))
	hashedTokenStr := hex.EncodeToString(hashedToken[:])

	var user models.User
	if err := reqDB(c).Where("verification_token = ? AND verification_token_expires > ?", hashedTokenStr, time.Now()).First(&user).Error; err != nil {
		SetFlash(c, "error", "Invalid or expired verification token.")
		return c.Redirect("/")
	}

	// Mark email as verified
	user.EmailVerified = true
	user.VerificationToken = "" // Clear token
	reqDB(c).Save(&user)

	AuditLog(c, "auth.email_verified", "user", user.ID, user.Username, nil)

	SetFlash(c, "success", "Your email has been verified successfully!")
	return c.Redirect("/")
}

// PostResendVerification resends verification email
func PostResendVerification(c *fiber.Ctx) error {
	sess, err := Store.Get(c)
	if err != nil || sess.Get("user_id") == nil {
		return c.Status(fiber.StatusUnauthorized).SendString("Please log in first")
	}

	userID := sess.Get("user_id").(uint)
	var user models.User
	if err := reqDB(c).First(&user, userID).Error; err != nil {
		return c.Status(fiber.StatusNotFound).SendString("User not found")
	}

	if user.EmailVerified {
		return c.Status(fiber.StatusBadRequest).SendString("Email already verified")
	}

	// Generate new verification token
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to generate verification token")
	}
	verificationToken := hex.EncodeToString(b)

	// Hash token before storing
	hashedToken := sha256.Sum256([]byte(verificationToken))
	user.VerificationToken = hex.EncodeToString(hashedToken[:])
	user.VerificationTokenExpires = time.Now().Add(24 * time.Hour)
	reqDB(c).Save(&user)

	// Send verification email
	baseURL := os.Getenv("BASE_URL")
	if baseURL == "" {
		baseURL = "http://localhost:3000"
	}
	verificationLink := fmt.Sprintf("%s/verify-email?token=%s", baseURL, verificationToken)

	if err := email.SendVerificationEmail(user.Email, verificationLink); err != nil {
		logger.FromContext(c.UserContext()).Error("email.verification_send_failed", logger.Err(err), slog.Uint64("user_id", uint64(user.ID)))
		return c.Status(fiber.StatusInternalServerError).SendString("Failed to send verification email")
	}

	return c.SendString("Verification email sent successfully")
}

// availableOAuthUsername returns base unchanged when it is not reserved and no
// user or organisation has it, otherwise base-N for the first free N. An empty
// base becomes "user". Exact
// case-insensitive equality is used because ILIKE would treat _ and % in
// names as wildcards.
func availableOAuthUsername(tx *gorm.DB, base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		// The provider sent neither a nickname nor a name.
		base = "user"
	}
	free, err := usernameFree(tx, base)
	if err != nil {
		return "", err
	}
	if free {
		return base, nil
	}
	for i := 1; i <= 20; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		free, err := usernameFree(tx, candidate)
		if err != nil {
			return "", err
		}
		if free {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no free username derived from %q", base)
}

// usernameFree reports whether name is neither reserved nor used by a user
// or organisation.
func usernameFree(tx *gorm.DB, name string) (bool, error) {
	if IsReservedName(name) {
		return false, nil
	}
	taken, err := nameTaken(tx, name, 0, 0)
	return !taken, err
}

// nameTaken reports whether name, compared case-insensitively, is used by a
// user or an organisation. Pass the id of the user or organisation being
// renamed as exceptUserID or exceptOrgID to exclude it; 0 excludes nothing.
func nameTaken(tx *gorm.DB, name string, exceptUserID, exceptOrgID uint) (bool, error) {
	var users, orgs int64
	if err := tx.Unscoped().Model(&models.User{}).Where(iEq("username"), name).Where("id <> ?", exceptUserID).Count(&users).Error; err != nil {
		return false, fmt.Errorf("database error checking username: %w", err)
	}
	if err := tx.Unscoped().Model(&models.Organization{}).Where(iEq("name"), name).Where("id <> ?", exceptOrgID).Count(&orgs).Error; err != nil {
		return false, fmt.Errorf("database error checking organization name: %w", err)
	}
	return users > 0 || orgs > 0, nil
}
