package traffic

import (
	"strings"

	"github.com/google/uuid"
	"howett.net/plist"
)

func (ca *CA) IOSProfile() ([]byte, error) {
	profileUUID := uuid.NewSHA1(uuid.NameSpaceOID, ca.CertDER())
	certificateUUID := uuid.NewSHA1(profileUUID, []byte("root-certificate"))
	identifier := "app.superman.traffic-ca." + profileUUID.String()
	return plist.Marshal(map[string]any{
		"PayloadType":        "Configuration",
		"PayloadVersion":     1,
		"PayloadIdentifier":  identifier,
		"PayloadUUID":        strings.ToUpper(profileUUID.String()),
		"PayloadDisplayName": ca.Name(),
		"PayloadContent": []map[string]any{{
			"PayloadType":                "com.apple.security.root",
			"PayloadVersion":             1,
			"PayloadIdentifier":          identifier + ".certificate",
			"PayloadUUID":                strings.ToUpper(certificateUUID.String()),
			"PayloadDisplayName":         ca.Name(),
			"PayloadCertificateFileName": "superman-ca.cer",
			"PayloadContent":             ca.CertDER(),
		}},
	}, plist.XMLFormat)
}
