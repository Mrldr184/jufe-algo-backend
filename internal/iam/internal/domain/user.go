package domain

// User is the login/session projection shared by repo and app.
//
// It lives in domain so the repo adapter and the use case agree on one shape
// without either importing the other (03 §1.1 layering).
type User struct {
	ID             string
	Username       string
	Name           string
	Role           string
	Status         string
	PasswordHash   string
	SessionVersion int
	AvatarURL      string
	StudentID      *string
}
