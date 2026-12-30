package modelapi

// messagesCodec fails closed until the messages adapter is implemented.
func messagesCodec(_ Target, _ []Message) (codec, error) {
	return codec{}, ErrUnavailable
}
