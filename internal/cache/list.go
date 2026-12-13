package cache

import "time"

type node struct {
	key       string
	value     string
	expiresAt time.Time
	prev      *node
	next      *node
}

type list struct {
	head *node
	tail *node
}

func newList() *list {
	head := &node{}
	tail := &node{}
	head.next = tail
	tail.prev = head
	return &list{head: head, tail: tail}
}

func (l *list) pushFront(n *node) {
	n.prev = l.head
	n.next = l.head.next
	l.head.next.prev = n
	l.head.next = n
}

func (l *list) unlink(n *node) {
	n.prev.next = n.next
	n.next.prev = n.prev
	n.prev = nil
	n.next = nil
}

func (l *list) moveToFront(n *node) {
	l.unlink(n)
	l.pushFront(n)
}

func (l *list) back() *node {
	if l.tail.prev == l.head {
		return nil
	}
	return l.tail.prev
}

func (l *list) removeBack() *node {
	if l.tail.prev == l.head {
		return nil
	}
	n := l.tail.prev
	l.unlink(n)
	return n
}
