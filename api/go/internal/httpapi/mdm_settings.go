package httpapi

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/gofiber/fiber/v3"
)

// One server-owned file; no credentials or paths are returned to the browser.
type AndroidSettings struct {
	path   string
	mu     sync.Mutex
	client atomic.Pointer[AndroidClient]
}

func NewAndroidSettings(directory string, legacy *AndroidClient) (*AndroidSettings, error) {
	if directory == "" {
		return nil, nil
	}
	if !filepath.IsAbs(directory) {
		return nil, errors.New("invalid MDM settings directory")
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("unsafe MDM settings directory")
	}
	s := &AndroidSettings{path: filepath.Join(directory, "android.json")}
	info, err = os.Lstat(s.path)
	if err == nil {
		if legacy != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 65536 {
			return nil, errors.New("unsafe or conflicting MDM credentials")
		}
		client, err := NewAndroidClient(s.path)
		if err != nil {
			return nil, err
		}
		s.client.Store(client)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *Server) androidClient() *AndroidClient {
	if s.Android != nil {
		return s.Android
	}
	if s.AndroidSettings != nil {
		return s.AndroidSettings.client.Load()
	}
	return nil
}

func (s *Server) mdmAndroidSetup(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if !mdmAdministrator(c) {
		return errForbidden()
	}
	if c.Method() == "POST" {
		if s.AndroidSettings == nil {
			return fiber.NewError(503, "Die Einrichtung über die Oberfläche muss einmalig auf dem Server aktiviert werden.")
		}
		if s.androidClient() != nil {
			return fiber.NewError(409, "Google-Zugang ist bereits eingerichtet. Bestehende Zugangsdaten werden nicht überschrieben.")
		}
		if len(c.Body()) == 0 || len(c.Body()) > 65536 {
			return fiber.NewError(400, "Bitte eine Google-Servicekonto-JSON-Datei mit höchstens 64 KB auswählen.")
		}
		account, err := parseGoogleServiceAccount(c.Body(), "https://www.googleapis.com/auth/androidmanagement")
		if err != nil {
			return fiber.NewError(400, "Ungültige Google-Servicekonto-Datei. Bitte den originalen JSON-Schlüssel auswählen.")
		}
		client := &AndroidClient{account: account, baseURL: "https://androidmanagement.googleapis.com/v1/"}
		if err := s.AndroidSettings.install(c.Context(), c.Body(), client); err != nil {
			return err
		}
		s.Logger.Info("MDM Google access configured", "actor", principal(c).User.Username)
	}
	client := s.androidClient()
	result := fiber.Map{"configured": client != nil, "can_upload": s.AndroidSettings != nil && client == nil}
	if client != nil {
		result["project_id"] = client.account.project
	}
	return c.JSON(result)
}

func (s *AndroidSettings) install(ctx context.Context, raw []byte, client *AndroidClient) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client.Load() != nil {
		return fiber.NewError(409, "Google-Zugang ist bereits eingerichtet.")
	}
	// Read-only probe verifies OAuth, enabled API and project permissions before persistence.
	var response struct {
		Enterprises []struct {
			Name string `json:"name"`
		} `json:"enterprises"`
	}
	if err := client.request(ctx, "GET", "enterprises?"+url.Values{"projectId": {client.account.project}, "pageSize": {"1"}}.Encode(), nil, &response); err != nil {
		return fiber.NewError(502, "Google-Zugang konnte nicht bestätigt werden. Android Management API, Servicekonto-Berechtigung und Projektfreigabe prüfen. Es wurde nichts gespeichert.")
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".android-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(raw); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	// Link is atomic and refuses overwrite, including another process's first setup.
	if err = os.Link(f.Name(), s.path); errors.Is(err, os.ErrExist) {
		return fiber.NewError(409, "Google-Zugang wurde bereits gespeichert. Bitte neu laden.")
	}
	if err != nil {
		return err
	}
	s.client.Store(client)
	return nil
}

type androidChoice struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

func (s *Server) mdmAndroidChoices(c fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	if !mdmAdministrator(c) {
		return errForbidden()
	}
	client := s.androidClient()
	if client == nil {
		return androidUnavailable()
	}
	enterprise := c.Query("enterprise")
	policies := strings.HasSuffix(c.Path(), "/policies/")
	if policies && !androidEnterprisePattern.MatchString(enterprise) {
		return fiber.NewError(400, "Zuerst ein Google-Unternehmen auswählen.")
	}
	choices, err := client.choices(c.Context(), enterprise, policies)
	if err != nil {
		return androidFailure()
	}
	return c.JSON(fiber.Map{"results": choices})
}

func (a *AndroidClient) choices(ctx context.Context, enterprise string, policies bool) ([]androidChoice, error) {
	choices := []androidChoice{}
	page := ""
	// ponytail: cap at 10,000 choices; add interactive server pagination for larger projects.
	for i := 0; i < 100; i++ {
		query := url.Values{"pageSize": {"100"}, "pageToken": {page}}
		path := "enterprises"
		if policies {
			path = enterprise + "/policies"
		} else {
			query.Set("projectId", a.account.project)
		}
		var response struct {
			Enterprises []struct {
				Name        string `json:"name"`
				DisplayName string `json:"enterpriseDisplayName"`
			} `json:"enterprises"`
			Policies []struct {
				Name string `json:"name"`
			} `json:"policies"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := a.request(ctx, "GET", path+"?"+query.Encode(), nil, &response); err != nil {
			return nil, err
		}
		if policies {
			for _, item := range response.Policies {
				if !androidResource(item.Name, enterprise, "policies") {
					return nil, &androidAPIError{}
				}
				choices = append(choices, androidChoice{item.Name, strings.TrimPrefix(item.Name, enterprise+"/policies/")})
			}
		} else {
			for _, item := range response.Enterprises {
				if !androidEnterprisePattern.MatchString(item.Name) {
					return nil, &androidAPIError{}
				}
				label := item.DisplayName
				if label == "" {
					label = strings.TrimPrefix(item.Name, "enterprises/")
				}
				choices = append(choices, androidChoice{item.Name, label})
			}
		}
		if response.NextPageToken == "" {
			return choices, nil
		}
		if response.NextPageToken == page {
			return nil, &androidAPIError{}
		}
		page = response.NextPageToken
	}
	return nil, &androidAPIError{}
}
