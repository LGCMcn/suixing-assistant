package modelapi

// responsesCodec fails closed until the responses adapter is implemented.
func responsesCodec(_ Target, _ []Message) (codec, error) {
	return codec{}, ErrUnavailable
}
