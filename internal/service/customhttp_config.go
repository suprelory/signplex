package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
)

func (c Config) sealCustomCredentials(site Site, a *Account, input AccountTokens) ([]byte, []byte, error) {
	if input.CustomCredentials == nil || input.Token != "" || input.AuthToken != "" || input.Cookie != "" || input.Refresh != "" || input.ExpiresAt != nil || input.AccessToken != nil || input.Username != nil || input.Password != nil {
		return nil, nil, InvalidInput("自定义 HTTP 账号请填写 custom_credentials")
	}
	if err := site.CustomHTTP.ValidateCredentials(input.CustomCredentials, true); err != nil {
		return nil, nil, InvalidInput(err.Error())
	}
	raw, _ := json.Marshal(input.CustomCredentials)
	scope := "custom-http/credentials/" + site.ID
	identity := string(raw)
	if len(input.CustomCredentials) == 0 {
		identity = a.ID
	} // anonymous accounts remain independent.
	return c.Vault.Seal(scope, a.ID, string(raw)), c.Vault.Fingerprint(scope, identity), nil
}
func saveCustomCredentialFields(ctx context.Context, tx *sql.Tx, a *Account, values map[string]string) error {
	a.CustomCredentialFields = []string{}
	for name, value := range values {
		if value != "" {
			a.CustomCredentialFields = append(a.CustomCredentialFields, name)
		}
	}
	sort.Strings(a.CustomCredentialFields)
	raw, _ := json.Marshal(a.CustomCredentialFields)
	_, err := tx.ExecContext(ctx, "UPDATE accounts SET custom_credential_fields=? WHERE id=?", string(raw), a.ID)
	return err
}
func (c Config) CustomCredentials(a Account) (map[string]string, error) {
	raw, err := c.Vault.Token("custom-http/credentials/"+a.SiteID, a.ID, a.Box)
	if err != nil {
		return nil, err
	}
	var values map[string]string
	if json.Unmarshal([]byte(raw), &values) != nil || values == nil {
		return nil, errors.New("自定义凭据无法读取")
	}
	return values, nil
}
