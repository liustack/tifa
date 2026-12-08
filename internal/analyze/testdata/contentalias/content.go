package site

import "github.com/liustack/tifa/content"

var Blog = content.Define[PostA](content.Source{Dir: "blog", Dated: true})

type Post struct {
	content.Entry
	Title string `json:"title"`
}

type PostA = Post
