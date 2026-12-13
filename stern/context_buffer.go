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
	afterRemaining int
}

func newLineContext(before, after int) *lineContext {
	if before <= 0 && after <= 0 {
		return nil
	}
	return &lineContext{
		before: before,
		after:  after,
	}
}

func (c *lineContext) process(content, timestamp string, matched bool, emit func(content, timestamp string)) {
	if matched {
		for i := range c.buf {
			entry := c.buf[(c.head+i)%len(c.buf)]
			emit(entry.content, entry.timestamp)
		}
		clear(c.buf)
		c.buf = c.buf[:0]
		c.head = 0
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
		line := bufferedLine{content: content, timestamp: timestamp}
		if len(c.buf) < c.before {
			c.buf = append(c.buf, line)
		} else {
			// buf is full: overwrite the oldest line
			c.buf[c.head] = line
			c.head = (c.head + 1) % c.before
		}
	}
}
