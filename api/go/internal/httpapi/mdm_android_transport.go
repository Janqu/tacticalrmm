package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type AndroidClient struct {
	account *googleServiceAccount
	baseURL string
}

func NewAndroidClient(path string) (*AndroidClient, error) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	account, err := loadGoogleServiceAccount(path, "https://www.googleapis.com/auth/androidmanagement")
	if err != nil || account == nil {
		return nil, errors.New("invalid Android Management credentials")
	}
	return &AndroidClient{account: account, baseURL: "https://androidmanagement.googleapis.com/v1/"}, nil
}

func (*AndroidClient) String() string   { return "Android Management client" }
func (*AndroidClient) GoString() string { return "Android Management client" }

// Never return Google's response body: it can contain tokens or customer data.
type androidAPIError struct{ status int }

func (*androidAPIError) Error() string { return "Android Management request failed" }

func (a *AndroidClient) request(ctx context.Context, method, path string, input, output any) error {
	access, err := a.account.oauthToken(ctx)
	if err != nil {
		return &androidAPIError{}
	}
	var body []byte
	if input != nil {
		body, err = json.Marshal(input)
		if err != nil {
			return &androidAPIError{}
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, a.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return &androidAPIError{}
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.account.client.Do(req)
	if err != nil {
		return &androidAPIError{}
	}
	defer res.Body.Close()
	if res.StatusCode == 401 {
		a.account.mu.Lock()
		if a.account.accessToken == access {
			a.account.accessToken = ""
		}
		a.account.mu.Unlock()
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 || (method == http.MethodDelete && res.StatusCode != http.StatusOK) {
		return &androidAPIError{status: res.StatusCode}
	}
	if output == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
	if err != nil || len(raw) > 4<<20 || json.Unmarshal(raw, output) != nil {
		return &androidAPIError{}
	}
	return nil
}

var androidEnterprisePattern = regexp.MustCompile(`^enterprises/[A-Za-z0-9_-]{1,128}$`)
var androidResourceID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func androidResource(name, enterprise, collection string) bool {
	prefix := enterprise + "/" + collection + "/"
	return androidEnterprisePattern.MatchString(enterprise) && strings.HasPrefix(name, prefix) && androidResourceID.MatchString(strings.TrimPrefix(name, prefix))
}

type androidToken struct {
	Name               string    `json:"name"`
	QRCode             string    `json:"qrCode"`
	AdditionalData     string    `json:"additionalData"`
	Expiration         time.Time `json:"expirationTimestamp"`
	PolicyName         string    `json:"policyName"`
	OneTimeOnly        bool      `json:"oneTimeOnly"`
	AllowPersonalUsage string    `json:"allowPersonalUsage"`
}

type androidDevice struct {
	Name                 string     `json:"name"`
	EnrollmentTokenData  string     `json:"enrollmentTokenData"`
	EnrollmentTokenName  string     `json:"enrollmentTokenName"`
	State                string     `json:"state"`
	AppliedState         string     `json:"appliedState"`
	ManagementMode       string     `json:"managementMode"`
	Ownership            string     `json:"ownership"`
	PolicyName           string     `json:"policyName"`
	AppliedPolicyName    string     `json:"appliedPolicyName"`
	PolicyCompliant      *bool      `json:"policyCompliant"`
	LastStatusReportTime *time.Time `json:"lastStatusReportTime"`
	HardwareInfo         struct {
		SerialNumber string `json:"serialNumber"`
		Model        string `json:"model"`
	} `json:"hardwareInfo"`
	SoftwareInfo struct {
		AndroidVersion string `json:"androidVersion"`
	} `json:"softwareInfo"`
}

// ponytail: scan at most 10,000 devices; add indexed Pub/Sub ingestion for larger fleets.
func (a *AndroidClient) findDevice(ctx context.Context, enterprise, nonce string) (androidDevice, error) {
	var found androidDevice
	page := ""
	for i := 0; i < 100; i++ {
		var response struct {
			Devices       []androidDevice `json:"devices"`
			NextPageToken string          `json:"nextPageToken"`
		}
		if err := a.request(ctx, "GET", enterprise+"/devices?"+url.Values{"pageSize": {"100"}, "pageToken": {page}}.Encode(), nil, &response); err != nil {
			return found, err
		}
		for _, device := range response.Devices {
			if device.EnrollmentTokenData == nonce {
				if found.Name != "" {
					return androidDevice{}, &androidAPIError{}
				}
				found = device
			}
		}
		if response.NextPageToken == "" {
			return found, nil
		}
		if response.NextPageToken == page {
			return androidDevice{}, &androidAPIError{}
		}
		page = response.NextPageToken
	}
	return androidDevice{}, &androidAPIError{}
}
