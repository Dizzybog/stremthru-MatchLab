package bittrawler

import (
	"net/http"

	"github.com/MunifTanjim/stremthru/core"
	"github.com/MunifTanjim/stremthru/internal/config"
	"github.com/MunifTanjim/stremthru/internal/request"
)

// versionResponse is the part of BitTrawler's GET /version answer used here.
type versionResponse struct {
	Version     string `json:"version"`
	StoreSchema int    `json:"store_schema"`
}

func (v *versionResponse) Unmarshal(res *http.Response, body []byte, out any) error {
	return core.UnmarshalJSON(res.StatusCode, body, out)
}

func (v *versionResponse) GetError(res *http.Response) error {
	return nil
}

// GetStoreSchema returns the store schema version of the running BitTrawler,
// which tells whether the shard layout read by GetTorrents still applies.
func GetStoreSchema() (int, error) {
	res, err := config.DefaultHTTPClient.Get(config.Integration.Bittrawler.BaseURL.JoinPath("/version").String())
	if err != nil {
		return 0, err
	}
	response := versionResponse{}
	if err = request.ProcessResponseBody(res, err, &response); err != nil {
		return 0, err
	}
	return response.StoreSchema, nil
}
