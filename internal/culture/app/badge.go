package app

import "context"

// CountPending returns the number of PENDING articles (admin review badge).
func (s *Service) CountPending(ctx context.Context) (int, error) {
	count, err := s.articles.CountByStatus(ctx, "PENDING")
	if err != nil {
		return 0, err
	}
	return count, nil
}
