package passkey

import (
	"uuid"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// Credential is a passkey as the server stores it: the WebAuthn specification's credential record.
type Credential struct {
	ID        []byte
	PublicKey []byte
	// AAGUID identifies the kind of authenticator, such as a passkey manager; it may be all zeros.
	AAGUID       uuid.UUID
	SignCount    uint32
	CloneWarning bool
	// Flags is the flags byte of the authenticator data the passkey was last used with: user present, user
	// verified, backup eligible (0x08), backed up (0x10). Backup eligible never changes, and a sign-in whose
	// response says otherwise fails.
	Flags      byte
	Transports []string
	// Attachment is "platform" for a passkey on the device itself, "cross-platform" for a security key or a
	// phone, or "" when the browser did not say.
	Attachment                string
	AttestationType           string
	AttestationFormat         string
	AttestationObject         []byte
	AttestationClientDataJSON []byte
}

func fromLibrary(c *webauthn.Credential) Credential {
	var aaguid uuid.UUID
	if len(c.Authenticator.AAGUID) == len(aaguid) {
		aaguid = uuid.UUID(c.Authenticator.AAGUID)
	}

	transports := make([]string, 0, len(c.Transport))
	for _, transport := range c.Transport {
		transports = append(transports, string(transport))
	}

	return Credential{
		ID:                        c.ID,
		PublicKey:                 c.PublicKey,
		AAGUID:                    aaguid,
		SignCount:                 c.Authenticator.SignCount,
		CloneWarning:              c.Authenticator.CloneWarning,
		Flags:                     byte(c.Flags.ProtocolValue()),
		Transports:                transports,
		Attachment:                string(c.Authenticator.Attachment),
		AttestationType:           c.AttestationType,
		AttestationFormat:         c.AttestationFormat,
		AttestationObject:         c.Attestation.Object,
		AttestationClientDataJSON: c.Attestation.ClientDataJSON,
	}
}

func (c Credential) toLibrary() webauthn.Credential {
	transports := make([]protocol.AuthenticatorTransport, 0, len(c.Transports))
	for _, transport := range c.Transports {
		transports = append(transports, protocol.AuthenticatorTransport(transport))
	}

	return webauthn.Credential{
		ID:                c.ID,
		PublicKey:         c.PublicKey,
		AttestationType:   c.AttestationType,
		AttestationFormat: c.AttestationFormat,
		Transport:         transports,
		Flags:             webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(c.Flags)),
		Authenticator: webauthn.Authenticator{
			AAGUID:       c.AAGUID[:],
			SignCount:    c.SignCount,
			CloneWarning: c.CloneWarning,
			Attachment:   protocol.AuthenticatorAttachment(c.Attachment),
		},
		Attestation: webauthn.CredentialAttestation{
			ClientDataJSON: c.AttestationClientDataJSON,
			Object:         c.AttestationObject,
		},
	}
}
