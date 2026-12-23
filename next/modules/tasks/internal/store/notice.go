package store

// FitMention preserves the key and comment ID at the start of the body.
func (d Delivery) FitMention(limit int) (string, string) {
	if limit < 64 {
		return "", d.Text
	}
	subject := clipped(d.Subject, limit/4)
	return subject, clipped(d.Text, limit-len(subject))
}
