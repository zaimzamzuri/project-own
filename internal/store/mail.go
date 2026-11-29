package store

import "time"

// MailDomain is a site's domain with email turned on. Mail for it is kept
// in /var/vmail/DOMAIN, backed up with the site.
type MailDomain struct {
	Domain    string    `json:"domain"`
	SiteID    string    `json:"siteId"`
	DKIM      string    `json:"dkim"` // the DKIM public key (base64), for its DNS record
	CreatedAt time.Time `json:"createdAt"`
}

// Mailbox is an email account. Hash is its password hash in Dovecot's form,
// such as {BLF-CRYPT}$2a$...; the password itself is never kept.
type Mailbox struct {
	Address   string    `json:"address"`
	Domain    string    `json:"domain"`
	Hash      string    `json:"hash"`
	QuotaMB   int       `json:"quotaMb,omitempty"` // 0: no limit
	CreatedAt time.Time `json:"createdAt"`
}

// MailAlias forwards an address to others, here or elsewhere.
type MailAlias struct {
	Address   string    `json:"address"`
	Domain    string    `json:"domain"`
	To        []string  `json:"to"`
	CreatedAt time.Time `json:"createdAt"`
}

func (st *State) MailDomainByName(d string) *MailDomain {
	for _, m := range st.MailDomains {
		if m.Domain == d {
			return m
		}
	}
	return nil
}

func (st *State) MailDomainFor(siteID string) *MailDomain {
	for _, m := range st.MailDomains {
		if m.SiteID == siteID {
			return m
		}
	}
	return nil
}

func (st *State) MailboxByAddress(a string) *Mailbox {
	for _, m := range st.Mailboxes {
		if m.Address == a {
			return m
		}
	}
	return nil
}

func (st *State) MailAliasByAddress(a string) *MailAlias {
	for _, m := range st.MailAliases {
		if m.Address == a {
			return m
		}
	}
	return nil
}
