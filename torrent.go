package main

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"strconv"
)

// Validate the entire bencoded document, rather than accepting HTML or a prefix.
func validTorrent(data []byte) error {
	_, err := torrentInfo(data)
	return err
}
func torrentInfoHash(data []byte) (string, error) {
	info, err := torrentInfo(data)
	if err != nil {
		return "", err
	}
	hash := sha1.Sum(info)
	return hex.EncodeToString(hash[:]), nil
}
func torrentInfo(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data) > 16<<20 || data[0] != 'd' {
		return nil, fmt.Errorf("получен некорректный torrent-файл")
	}
	p := 0
	hasInfo := false
	infoStart, infoEnd := 0, 0
	var parse func(int) error
	readString := func() (string, error) {
		start := p
		for p < len(data) && data[p] >= '0' && data[p] <= '9' {
			p++
		}
		if p == start || p >= len(data) || data[p] != ':' {
			return "", fmt.Errorf("invalid bencode string")
		}
		raw := data[start:p]
		if len(raw) > 1 && raw[0] == '0' {
			return "", fmt.Errorf("invalid length")
		}
		n, err := strconv.Atoi(string(raw))
		p++
		if err != nil || n < 0 || n > len(data)-p {
			return "", fmt.Errorf("invalid length")
		}
		v := string(data[p : p+n])
		p += n
		return v, nil
	}
	parse = func(depth int) error {
		if depth > 64 || p >= len(data) {
			return fmt.Errorf("invalid bencode nesting")
		}
		switch data[p] {
		case 'd':
			p++
			for p < len(data) && data[p] != 'e' {
				key, err := readString()
				if err != nil {
					return err
				}
				if depth == 0 && key == "info" {
					if hasInfo || p >= len(data) || data[p] != 'd' {
						return fmt.Errorf("invalid info dictionary")
					}
					hasInfo = true
					infoStart = p
				}
				if err = parse(depth + 1); err != nil {
					return err
				}
				if depth == 0 && key == "info" {
					infoEnd = p
				}
			}
			if p >= len(data) {
				return fmt.Errorf("unterminated dictionary")
			}
			p++
		case 'l':
			p++
			for p < len(data) && data[p] != 'e' {
				if err := parse(depth + 1); err != nil {
					return err
				}
			}
			if p >= len(data) {
				return fmt.Errorf("unterminated list")
			}
			p++
		case 'i':
			p++
			end := bytes.IndexByte(data[p:], 'e')
			if end < 0 {
				return fmt.Errorf("invalid integer")
			}
			s := string(data[p : p+end])
			if s == "" || s == "-0" || len(s) > 1 && s[0] == '0' || len(s) > 2 && s[:2] == "-0" {
				return fmt.Errorf("invalid integer")
			}
			if _, err := strconv.ParseInt(s, 10, 64); err != nil {
				return err
			}
			p += end + 1
		default:
			if _, err := readString(); err != nil {
				return err
			}
		}
		return nil
	}
	if err := parse(0); err != nil || p != len(data) || !hasInfo {
		return nil, fmt.Errorf("получен некорректный torrent-файл")
	}
	return data[infoStart:infoEnd], nil
}
