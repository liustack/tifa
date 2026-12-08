package site

import "github.com/liustack/tifa/content"

var (
	Blog = content.Define[Post](content.Source{Dir: "blog", Dated: true})
	Docs = content.Define[Post](content.Source{Dir: "docs"})
)

type Post struct {
	content.Entry
	Title string `json:"title"`
}
