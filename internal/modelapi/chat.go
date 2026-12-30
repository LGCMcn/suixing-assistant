package modelapi

// chatCodec fails closed until the chat adapter is implemented.
func chatCodec(_ Target, _ []Message) (codec, error) {
	return codec{}, ErrUnavailable
}
