package domain

import "time"

// Student is one roster student (org.students). It is not an account: the
// student number only becomes a user after a successful claim.
type Student struct {
	StudentID       string
	Name            string
	College         string
	Major           string
	AdminClassID    string // "" when the student only has an elective class
	ElectiveClassID string // "" when the student only has an admin class
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// AdminClass reports whether the student has an administrative class.
func (s Student) AdminClass() bool { return s.AdminClassID != "" }

// ElectiveClass reports whether the student has an elective class.
func (s Student) ElectiveClass() bool { return s.ElectiveClassID != "" }
