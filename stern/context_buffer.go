package stern

type bufferedLine struct {
	content   string
	timestamp string
}

// lineContext tracks preceding and trailing context lines around --include
// matches for a single log stream.
type lineContext struct {
	before         int
	after          int
	buf            []bufferedLine
	head           int
	count          int
	afterRemaining int
}

func newLineContext(before, after int) *lineContext {
	if before <= 0 && after <= 0 {
		return nil
	}
	var buf []bufferedLine
	if before > 0 {
		buf = make([]bufferedLine, before)
	}
	return &lineContext{
		before: before,
		after:  after,
		buf:    buf,
	}
}

func (c *lineContext) process(content, timestamp string, matched bool, emit func(content, timestamp string)) {
	if matched {
		for i := 0; i < c.count; i++ {
			entry := c.buf[(c.head+i)%c.before]
			emit(entry.content, entry.timestamp)
		}
		clear(c.buf)
		c.head = 0
		c.count = 0
		emit(content, timestamp)
		c.afterRemaining = c.after
		return
	}

	if c.afterRemaining > 0 {
		emit(content, timestamp)
		c.afterRemaining--
		return
	}

	if c.before > 0 {
		idx := (c.head + c.count) % c.before
		c.buf[idx] = bufferedLine{content: content, timestamp: timestamp}
		if c.count < c.before {
			c.count++
		} else {
			c.head = (c.head + 1) % c.before
		}
	}
}
