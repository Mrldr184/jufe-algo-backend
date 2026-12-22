package app

// ── 25. content_culture · 内容与文化概览 ─────────────────────────────

type contentCultureState string

const (
	contentCultureAllQuietBoth         contentCultureState = "ALL_QUIET_BOTH"
	contentCultureAllQuietPrevActive   contentCultureState = "ALL_QUIET_PREV_ACTIVE"
	contentCulturePublishedAndBulletin contentCultureState = "PUBLISHED_AND_BULLETIN"
	contentCulturePublishedOnly        contentCultureState = "PUBLISHED_ONLY"
	contentCultureBulletinOnly         contentCultureState = "BULLETIN_ONLY"
	contentCultureInteractionOnly      contentCultureState = "INTERACTION_ONLY"
	contentCultureHonorsOnly           contentCultureState = "HONORS_ONLY"
	contentCultureDraftsOnly           contentCultureState = "DRAFTS_ONLY"
)

var contentCultureStates = []contentCultureState{contentCultureAllQuietBoth, contentCultureAllQuietPrevActive, contentCulturePublishedAndBulletin, contentCulturePublishedOnly, contentCultureBulletinOnly, contentCultureInteractionOnly, contentCultureHonorsOnly, contentCultureDraftsOnly}

const contentCultureFallback = "内容与文化概览出现暂未覆盖的数据组合，先以栏内数字为准。"

type contentCultureView struct {
	ok                          bool
	published, created          int64
	bulletins, likes, favorites int64
	honors, interactions        int64
	curSum, prevSum             int64
}

func contentCultureViewFor(rc *reportContext) contentCultureView {
	cur, prev := rc.facts.Culture, rc.facts.PrevCulture
	values := []int64{cur.ArticlesPublished, cur.ArticlesCreated, cur.LikesAdded, cur.FavoritesAdded, cur.HonorsCount, rc.facts.Bulletins,
		prev.ArticlesPublished, prev.ArticlesCreated, prev.LikesAdded, prev.FavoritesAdded, prev.HonorsCount, rc.facts.PrevBulletins}
	view := contentCultureView{ok: allNonNegative(values)}
	view.published, view.created, view.bulletins, view.likes, view.favorites, view.honors = cur.ArticlesPublished, cur.ArticlesCreated, rc.facts.Bulletins, cur.LikesAdded, cur.FavoritesAdded, cur.HonorsCount
	view.interactions = view.likes + view.favorites
	view.curSum = view.published + view.created + view.bulletins + view.interactions + view.honors
	view.prevSum = prev.ArticlesPublished + prev.ArticlesCreated + prev.LikesAdded + prev.FavoritesAdded + prev.HonorsCount + rc.facts.PrevBulletins
	return view
}

var contentCultureRules = []commentRule[contentCultureState]{
	{state: contentCultureAllQuietBoth, when: func(rc *reportContext) bool {
		v := contentCultureViewFor(rc)
		return v.ok && v.curSum == 0 && v.prevSum == 0
	}, tpl: "两个周期都没有新文章、公告或互动，内容区在静静蓄力，等下一次更新。"},
	{state: contentCultureAllQuietPrevActive, when: func(rc *reportContext) bool {
		v := contentCultureViewFor(rc)
		return v.ok && v.curSum == 0 && v.prevSum > 0
	}, tpl: "本期内容区暂歇一口气，没有新文章、公告或互动，上期的热闹先收着。"},
	{state: contentCulturePublishedAndBulletin, when: func(rc *reportContext) bool {
		v := contentCultureViewFor(rc)
		return v.ok && v.published > 0 && v.bulletins > 0
	}, tpl: "本期发布了 {published} 篇文章和 {bulletins} 篇公告，内容区有了新气象。", vars: func(rc *reportContext) map[string]string {
		v := contentCultureViewFor(rc)
		return map[string]string{"published": fmtCount(v.published), "bulletins": fmtCount(v.bulletins)}
	}},
	{state: contentCulturePublishedOnly, when: func(rc *reportContext) bool {
		v := contentCultureViewFor(rc)
		return v.ok && v.published > 0 && v.bulletins == 0
	}, tpl: "本期发布了 {published} 篇文章，暂时没有新公告，文章区先热闹起来。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"published": fmtCount(contentCultureViewFor(rc).published)}
	}},
	{state: contentCultureBulletinOnly, when: func(rc *reportContext) bool {
		v := contentCultureViewFor(rc)
		return v.ok && v.published == 0 && v.bulletins > 0
	}, tpl: "本期新发 {bulletins} 篇公告，暂时没有新文章，公告栏先热闹起来。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"bulletins": fmtCount(contentCultureViewFor(rc).bulletins)}
	}},
	{state: contentCultureInteractionOnly, when: func(rc *reportContext) bool {
		v := contentCultureViewFor(rc)
		return v.ok && v.published == 0 && v.bulletins == 0 && v.interactions > 0
	}, tpl: "本期没有新发布，但新增点赞与收藏共 {interactions} 次，旧内容还被惦记。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"interactions": fmtCount(contentCultureViewFor(rc).interactions)}
	}},
	{state: contentCultureHonorsOnly, when: func(rc *reportContext) bool {
		v := contentCultureViewFor(rc)
		return v.ok && v.published == 0 && v.bulletins == 0 && v.interactions == 0 && v.honors > 0
	}, tpl: "本期没有新文章和公告，但新增了 {honors} 项荣誉，喜讯先到了。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"honors": fmtCount(contentCultureViewFor(rc).honors)}
	}},
	{state: contentCultureDraftsOnly, when: func(rc *reportContext) bool {
		v := contentCultureViewFor(rc)
		return v.ok && v.published == 0 && v.bulletins == 0 && v.interactions == 0 && v.honors == 0 && v.created > 0
	}, tpl: "本期新写了 {created} 篇文章，还没有正式发布，先给创作者留点时间。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"created": fmtCount(contentCultureViewFor(rc).created)}
	}},
}

func commentContentCulture(rc *reportContext) string {
	return sectionComment(contentCultureRules, rc, contentCultureFallback)
}

// ── 26. culture_categories · 本期发布文章分类 ────────────────────────

type cultureCategoriesState string

const (
	cultureCategoriesEmpty        cultureCategoriesState = "EMPTY"
	cultureCategoriesLowVolume    cultureCategoriesState = "LOW_VOLUME"
	cultureCategoriesTopTie       cultureCategoriesState = "TOP_TIE"
	cultureCategoriesNewsLeads    cultureCategoriesState = "NEWS_LEADS"
	cultureCategoriesNoteLeads    cultureCategoriesState = "NOTE_LEADS"
	cultureCategoriesGalleryLeads cultureCategoriesState = "GALLERY_LEADS"
	cultureCategoriesHonorLeads   cultureCategoriesState = "HONOR_LEADS"
	cultureCategoriesClubLeads    cultureCategoriesState = "CLUB_LEADS"
)

var cultureCategoriesStates = []cultureCategoriesState{cultureCategoriesEmpty, cultureCategoriesLowVolume, cultureCategoriesTopTie, cultureCategoriesNewsLeads, cultureCategoriesNoteLeads, cultureCategoriesGalleryLeads, cultureCategoriesHonorLeads, cultureCategoriesClubLeads}

const cultureCategoriesFallback = "本期发布文章分类出现暂未覆盖的数据组合，先以栏内数字为准。"

var cultureCategoryOrder = []string{"NEWS", "NOTE", "GALLERY", "HONOR", "CLUB"}

type cultureCategoriesView struct {
	ok       bool
	total    int64
	top      int64
	topCount int
	topIdx   int
}

func cultureCategoriesViewFor(rc *reportContext) cultureCategoriesView {
	cur := rc.facts.Culture
	values := make([]int64, 0, len(cultureCategoryOrder))
	for _, key := range cultureCategoryOrder {
		values = append(values, cur.CategoryCounts[key])
	}
	top, topCount, _ := topStats(values)
	return cultureCategoriesView{ok: cur.ArticlesPublished >= 0 && allNonNegative(values) && sumInts(values) == cur.ArticlesPublished, total: cur.ArticlesPublished, top: top, topCount: topCount, topIdx: topIndex(values)}
}

func cultureCategoriesLeadVars(rc *reportContext) map[string]string {
	v := cultureCategoriesViewFor(rc)
	return map[string]string{"top": fmtCount(v.top), "share": fmtPct(v.top, v.total)}
}

var cultureCategoriesRules = []commentRule[cultureCategoriesState]{
	{state: cultureCategoriesEmpty, when: func(rc *reportContext) bool { v := cultureCategoriesViewFor(rc); return v.ok && v.total == 0 }, tpl: "本期没有已发布的文章，分类分布先留白，等第一篇新稿上线。"},
	{state: cultureCategoriesLowVolume, when: func(rc *reportContext) bool {
		v := cultureCategoriesViewFor(rc)
		return v.ok && v.total > 0 && v.total < 3
	}, tpl: "本期只发布了 {total} 篇文章，分类分布还很简单，先记下这份起步。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"total": fmtCount(cultureCategoriesViewFor(rc).total)}
	}},
	{state: cultureCategoriesTopTie, when: func(rc *reportContext) bool {
		v := cultureCategoriesViewFor(rc)
		return v.ok && v.total >= 3 && v.topCount >= 2
	}, tpl: "本期文章类型很均衡，{tieCount} 个类别并列最多，各有 {top} 篇。", vars: func(rc *reportContext) map[string]string {
		v := cultureCategoriesViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "top": fmtCount(v.top)}
	}},
	{state: cultureCategoriesNewsLeads, when: func(rc *reportContext) bool {
		v := cultureCategoriesViewFor(rc)
		return v.ok && v.total >= 3 && v.topCount == 1 && v.topIdx == 0
	}, tpl: "新闻成了本期主力，{top} 篇、占 {share}，站里的新鲜事不少。", vars: cultureCategoriesLeadVars},
	{state: cultureCategoriesNoteLeads, when: func(rc *reportContext) bool {
		v := cultureCategoriesViewFor(rc)
		return v.ok && v.total >= 3 && v.topCount == 1 && v.topIdx == 1
	}, tpl: "笔记最多，{top} 篇、占 {share}，大家把学习记录写进了文章里。", vars: cultureCategoriesLeadVars},
	{state: cultureCategoriesGalleryLeads, when: func(rc *reportContext) bool {
		v := cultureCategoriesViewFor(rc)
		return v.ok && v.total >= 3 && v.topCount == 1 && v.topIdx == 2
	}, tpl: "图集挑起了大梁，{top} 篇、占 {share}，这期的故事用画面来讲。", vars: cultureCategoriesLeadVars},
	{state: cultureCategoriesHonorLeads, when: func(rc *reportContext) bool {
		v := cultureCategoriesViewFor(rc)
		return v.ok && v.total >= 3 && v.topCount == 1 && v.topIdx == 3
	}, tpl: "荣誉类文章最多，{top} 篇、占 {share}，喜报成了本期主角。", vars: cultureCategoriesLeadVars},
	{state: cultureCategoriesClubLeads, when: func(rc *reportContext) bool {
		v := cultureCategoriesViewFor(rc)
		return v.ok && v.total >= 3 && v.topCount == 1 && v.topIdx == 4
	}, tpl: "社团类文章最多，{top} 篇、占 {share}，社团活动的热度很高。", vars: cultureCategoriesLeadVars},
}

func commentCultureCategories(rc *reportContext) string {
	return sectionComment(cultureCategoriesRules, rc, cultureCategoriesFallback)
}

// ── 27. culture_top_articles · 本期热门文章 Top 5 ────────────────────

type cultureTopArticlesState string

const (
	cultureTopArticlesEmpty         cultureTopArticlesState = "EMPTY"
	cultureTopArticlesNoViews       cultureTopArticlesState = "NO_VIEWS"
	cultureTopArticlesSingleArticle cultureTopArticlesState = "SINGLE_ARTICLE"
	cultureTopArticlesTopTie        cultureTopArticlesState = "TOP_TIE"
	cultureTopArticlesSoleRead      cultureTopArticlesState = "SOLE_READ"
	cultureTopArticlesDominant      cultureTopArticlesState = "DOMINANT"
	cultureTopArticlesLead          cultureTopArticlesState = "LEAD"
)

var cultureTopArticlesStates = []cultureTopArticlesState{cultureTopArticlesEmpty, cultureTopArticlesNoViews, cultureTopArticlesSingleArticle, cultureTopArticlesTopTie, cultureTopArticlesSoleRead, cultureTopArticlesDominant, cultureTopArticlesLead}

const cultureTopArticlesFallback = "本期热门文章出现暂未覆盖的数据组合，先以表内数字为准。"

type cultureTopArticlesView struct {
	ok       bool
	n        int
	top      int64
	topCount int
	second   int64
}

func cultureTopArticlesViewFor(rc *reportContext) cultureTopArticlesView {
	rows := rc.facts.Culture.TopArticles
	values := make([]int64, 0, len(rows))
	ok := true
	for _, row := range rows {
		if row.Views < 0 || row.Likes < 0 || row.Favorites < 0 {
			ok = false
		}
		values = append(values, row.Views)
	}
	top, topCount, second := topStats(values)
	return cultureTopArticlesView{ok: ok, n: len(rows), top: top, topCount: topCount, second: second}
}

var cultureTopArticlesRules = []commentRule[cultureTopArticlesState]{
	{state: cultureTopArticlesEmpty, when: func(rc *reportContext) bool { v := cultureTopArticlesViewFor(rc); return v.ok && v.n == 0 }, tpl: "本期没有已发布的文章，热门文章榜先空着，等第一篇新稿来暖场。"},
	{state: cultureTopArticlesNoViews, when: func(rc *reportContext) bool { v := cultureTopArticlesViewFor(rc); return v.ok && v.n > 0 && v.top == 0 }, tpl: "榜上文章目前都还没有阅读，先安静地等第一位读者。"},
	{state: cultureTopArticlesSingleArticle, when: func(rc *reportContext) bool {
		v := cultureTopArticlesViewFor(rc)
		return v.ok && v.n == 1 && v.top > 0
	}, tpl: "本期只有 1 篇文章上架，目前有 {views} 次阅读，独自撑起这份榜单。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"views": fmtCount(cultureTopArticlesViewFor(rc).top)}
	}},
	{state: cultureTopArticlesTopTie, when: func(rc *reportContext) bool {
		v := cultureTopArticlesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount >= 2
	}, tpl: "榜上 {tieCount} 篇阅读并列最多，各有 {views} 次，读者们各有心头好。", vars: func(rc *reportContext) map[string]string {
		v := cultureTopArticlesViewFor(rc)
		return map[string]string{"tieCount": fmtCount(int64(v.topCount)), "views": fmtCount(v.top)}
	}},
	{state: cultureTopArticlesSoleRead, when: func(rc *reportContext) bool {
		v := cultureTopArticlesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.second == 0
	}, tpl: "榜上只有榜首文章有阅读，目前 {views} 次，其他文章还在等第一位读者。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"views": fmtCount(cultureTopArticlesViewFor(rc).top)}
	}},
	{state: cultureTopArticlesDominant, when: func(rc *reportContext) bool {
		v := cultureTopArticlesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1 && v.second > 0 && v.top >= 2*v.second
	}, tpl: "榜首文章有 {views} 次阅读，是第二名的两倍以上，关注度很集中。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"views": fmtCount(cultureTopArticlesViewFor(rc).top)}
	}},
	{state: cultureTopArticlesLead, when: func(rc *reportContext) bool {
		v := cultureTopArticlesViewFor(rc)
		return v.ok && v.top > 0 && v.topCount == 1
	}, tpl: "榜首文章目前有 {views} 次阅读，第二名 {second} 次，榜单很有看头。", vars: func(rc *reportContext) map[string]string {
		v := cultureTopArticlesViewFor(rc)
		return map[string]string{"views": fmtCount(v.top), "second": fmtCount(v.second)}
	}},
}

func commentCultureTopArticles(rc *reportContext) string {
	return sectionComment(cultureTopArticlesRules, rc, cultureTopArticlesFallback)
}

// ── 28. honors · 本期新增荣誉 ───────────────────────────────────────

type honorsState string

const (
	honorsEmpty              honorsState = "EMPTY"
	honorsSingleHonor        honorsState = "SINGLE_HONOR"
	honorsSingleContestMulti honorsState = "SINGLE_CONTEST_MULTI"
	honorsMultiContest       honorsState = "MULTI_CONTEST"
)

var honorsStates = []honorsState{honorsEmpty, honorsSingleHonor, honorsSingleContestMulti, honorsMultiContest}

const honorsFallback = "本期新增荣誉出现暂未覆盖的数据组合，先以表内数字为准。"

type honorsView struct {
	n        int
	contests int
}

func honorsViewFor(rc *reportContext) honorsView {
	rows := rc.facts.Culture.Honors
	names := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		names[row.ContestName] = struct{}{}
	}
	return honorsView{n: len(rows), contests: len(names)}
}

var honorsRules = []commentRule[honorsState]{
	{state: honorsEmpty, when: func(rc *reportContext) bool { return honorsViewFor(rc).n == 0 }, tpl: "本期没有新增荣誉，荣誉墙先静候佳音，等下一份喜报。"},
	{state: honorsSingleHonor, when: func(rc *reportContext) bool { return honorsViewFor(rc).n == 1 }, tpl: "本期新增 1 项荣誉，喜报独一份，荣誉墙先亮起来。"},
	{state: honorsSingleContestMulti, when: func(rc *reportContext) bool {
		v := honorsViewFor(rc)
		return v.n > 1 && v.contests == 1
	}, tpl: "本期新增 {n} 项荣誉，都来自同一场赛事，喜报扎堆而来。", vars: func(rc *reportContext) map[string]string {
		return map[string]string{"n": fmtCount(int64(honorsViewFor(rc).n))}
	}},
	{state: honorsMultiContest, when: func(rc *reportContext) bool {
		v := honorsViewFor(rc)
		return v.n > 1 && v.contests > 1
	}, tpl: "本期新增 {n} 项荣誉，来自 {contests} 场赛事，好消息接连不断。", vars: func(rc *reportContext) map[string]string {
		v := honorsViewFor(rc)
		return map[string]string{"n": fmtCount(int64(v.n)), "contests": fmtCount(int64(v.contests))}
	}},
}

func commentHonors(rc *reportContext) string {
	return sectionComment(honorsRules, rc, honorsFallback)
}
