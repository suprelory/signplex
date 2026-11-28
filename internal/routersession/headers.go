package routersession

import (
	"net/http"
	"strconv"
)

func SetUserID(req *http.Request, id int64) {
	if id > 0 {
		for _, key := range []string{"New-API-User", "Veloera-User", "voapi-user", "User-id", "Rix-Api-User", "neo-api-user"} {
			req.Header.Set(key, strconv.FormatInt(id, 10))
		}
	}
}
