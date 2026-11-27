package dating

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"sadbot/internal/domain"
	"sadbot/internal/engine"
	"sadbot/internal/repository/postgres"
	"sadbot/internal/telegram"

	"github.com/google/uuid"
)

// Browse is the Tinder-style card deck (phase 2): free like quota per day,
// paid extra likes, superlike with daily cap, direct chat, mutual connect.
// All costs/limits come from the bot's merged prices (per-bot dynamic).

func dayStart() time.Time { return time.Now().UTC().Truncate(24 * time.Hour) }

// browseLikeCost returns the coin cost of one like (0 = free).
func browseLikeCost(bc *engine.BotContext, subscribed bool, likesToday int) int {
	if subscribed {
		return 0
	}
	if likesToday < bc.PriceInt("browse_free_likes", 10) {
		return 0
	}
	return bc.PriceInt("browse_like_cost", 1)
}

// oppositeGender for the browse deck ("" viewer gender → all).
func oppositeGender(viewerGender string) string {
	switch viewerGender {
	case "male":
		return "female"
	case "female":
		return "male"
	}
	return ""
}

// browseCaption renders the card text.
func browseCaption(t *domain.DatingProfile, likeCost, freeLeft int, subscribed bool) string {
	name := "?"
	if t.Name != nil {
		name = *t.Name
	}
	age := "?"
	if t.Age != nil {
		age = strconv.Itoa(*t.Age)
	}
	genderLine := ""
	if t.Gender != nil {
		if *t.Gender == "female" {
			genderLine = "👩 خانم\n"
		} else {
			genderLine = "👨 آقا\n"
		}
	}
	city := ""
	if t.City != nil && *t.City != "" {
		city = "📍 " + *t.City
	}
	province := ""
	if t.Province != nil && *t.Province != "" && (t.City == nil || *t.City == "" || *t.Province != *t.City) {
		if city != "" {
			province = "، " + *t.Province
		} else {
			province = "📍 " + *t.Province
		}
	}

	var sb strings.Builder
	sb.WriteString(name + "\n")
	sb.WriteString("🎂 " + age + " ساله\n")
	sb.WriteString(genderLine)
	if city != "" || province != "" {
		sb.WriteString(city + province + "\n")
	}
	sb.WriteString("⭐ " + formatRating(t.Rating, t.TotalRatings) + "\n")

	// interests
	if len(t.Interests) > 0 {
		shown := t.Interests
		if len(shown) > 5 {
			shown = shown[:5]
		}
		sb.WriteString("🎯 " + strings.Join(shown, " · ") + "\n")
	}

	sb.WriteString("\n")
	switch {
	case subscribed:
		sb.WriteString("💎 لایک رایگان (پریموم)")
	case likeCost == 0:
		sb.WriteString(fmt.Sprintf("💚 لایک رایگان (%d باقی‌مانده)", freeLeft))
	default:
		sb.WriteString(fmt.Sprintf("💛 لایک: %d سکه", likeCost))
	}
	return sb.String()
}

func browseButtons(likeCost, superCost, directCost int) [][]engine.InlineButton {
	likeLabel := "❤️ لایک"
	if likeCost > 0 {
		likeLabel = fmt.Sprintf("❤️ لایک (%d سکه)", likeCost)
	}
	superLabel := "⭐ سوپرلایک"
	if superCost > 0 {
		superLabel = fmt.Sprintf("⭐ سوپرلایک (%d سکه)", superCost)
	}
	directLabel := "💬 چت مستقیم"
	if directCost > 0 {
		directLabel = fmt.Sprintf("💬 چت مستقیم (%d سکه)", directCost)
	}
	return [][]engine.InlineButton{
		{{Label: likeLabel, Callback: "act:browse:like"}, {Label: superLabel, Callback: "act:browse:super"}},
		{{Label: directLabel, Callback: "act:browse:chat"}, {Label: "👉 بعدی ←", Callback: "act:browse:next"}},
		{{Label: "🏠 منوی اصلی", Callback: "act:browse:exit"}},
	}
}

// startBrowse enters the browse scene and shows the first card. Plain entry
// («💘 مرور پروفایل‌ها») always starts an unfiltered deck.
func startBrowse(bc *engine.BotContext, st *Store) bool {
	if denyIfBlocked(bc, st) {
		return true
	}
	if denyIfDeactivated(bc, st, botUUID(bc)) {
		return true
	}
	clearBrowseFilters(bc)
	bc.State["scene"] = "browse"
	bc.State["step"] = ""
	bc.SaveState()
	return showNextCard(bc, st)
}

// startFilteredBrowse enters browse with wizard-chosen constraints
// (kpkchat «جستجوی کاربران» browse mode: free filtered deck). gender "" or
// "any" keeps the default opposite-gender baseline.
func startFilteredBrowse(bc *engine.BotContext, st *Store, gender, province, city string, interests []string, ageMin, ageMax int) bool {
	if denyIfBlocked(bc, st) {
		return true
	}
	if denyIfDeactivated(bc, st, botUUID(bc)) {
		return true
	}
	data := dataMap(bc)
	if gender == "female" || gender == "male" {
		data["browse_gender"] = gender
	} else {
		delete(data, "browse_gender")
	}
	if province != "" {
		data["browse_province"] = province
	} else {
		delete(data, "browse_province")
	}
	if city != "" {
		data["browse_city"] = city
	} else {
		delete(data, "browse_city")
	}
	if len(interests) > 0 {
		data["browse_interests"] = interests
	} else {
		delete(data, "browse_interests")
	}
	if ageMin > 0 {
		data["browse_age_min"] = ageMin
	} else {
		delete(data, "browse_age_min")
	}
	if ageMax > 0 {
		data["browse_age_max"] = ageMax
	} else {
		delete(data, "browse_age_max")
	}
	bc.State["scene"] = "browse"
	bc.State["step"] = ""
	bc.SaveState()
	return showNextCard(bc, st)
}

func clearBrowseFilters(bc *engine.BotContext) {
	data := dataMap(bc)
	delete(data, "browse_gender")
	delete(data, "browse_province")
	delete(data, "browse_city")
	delete(data, "browse_interests")
	delete(data, "browse_age_min")
	delete(data, "browse_age_max")
}

func showNextCard(bc *engine.BotContext, st *Store) bool {
	ctx := engineBG()
	botID := botUUID(bc)
	viewer, err := st.Profile(ctx, botID, bc.UserID)
	if err != nil {
		bc.Reply("خطا. /start بزن.")
		return true
	}
	data := dataMap(bc)
	want := oppositeGender(derefStr(viewer.Gender))
	if g := stateString(data["browse_gender"]); g == "male" || g == "female" {
		want = g
	}
	filt := postgres.BrowseFilter{
		Gender:         want,
		ProvinceFilter: stateString(data["browse_province"]),
		City:           stateString(data["browse_city"]),
		Interests:      toStringSlice(data["browse_interests"]),
		AgeMin:         stateInt(data["browse_age_min"]),
		AgeMax:         stateInt(data["browse_age_max"]),
	}
	cands, err := st.Repo().BrowseCandidatesFiltered(ctx, botID, bc.UserID, filt, 1)
	if err != nil {
		bc.Reply("خطا در مرور پروفایل‌ها. دوباره تلاش کن.")
		return true
	}
	prevCard := stateInt(data["browse_card_msg"])
	if len(cands) == 0 {
		delete(data, "browse_target")
		clearBrowseFilters(bc)
		bc.SaveState()
		goHome(bc, ttext(bc, "search.empty", "فعلاً کسی برای مرور باقی نمونده 😅\nکمی بعد دوباره سر بزن."))
		return true
	}
	t := cands[0]
	data["browse_target"] = t.UserID

	likesToday, _ := st.Repo().CountLikesSince(ctx, botID, bc.UserID, dayStart())
	sub := hasSubscription(bc, botID)
	freeQuota := bc.PriceInt("browse_free_likes", 10)
	freeLeft := freeQuota - likesToday
	if freeLeft < 0 {
		freeLeft = 0
	}
	likeCost := browseLikeCost(bc, sub, likesToday)
	superCost := bc.PriceInt("superlike_cost", 3)
	directCost := bc.PriceInt("direct_chat_cost", 5)
	caption := browseCaption(&t, likeCost, freeLeft, sub)
	buttons := browseButtons(likeCost, superCost, directCost)
	// track the card message so exits (reply-keyboard home label has no
	// callback MsgID pointing at the card) can close it in place
	msgID := int64(0)
	isPhoto := false
	if t.PhotoFileID != nil && *t.PhotoFileID != "" {
		if m := bc.SendPhotoKBD(bc.ChatID, *t.PhotoFileID, caption, buttons); m != nil {
			msgID = m.MessageID
			isPhoto = len(m.Photo) > 0
		}
	} else {
		if m := bc.ReplyInline(caption, buttons); m != nil {
			msgID = m.MessageID
		}
	}
	if msgID > 0 {
		// the engine's viewDrop already replaced the tracked previous screen
		// as part of this send; the extra delete covers a card left untracked
		// by legacy state. Only runs when the new card actually landed — a
		// failed send must never leave the chat empty.
		if prevCard > 0 && int64(prevCard) != msgID {
			if d, ok := bc.Sender.(engine.MessageDeleter); ok {
				_ = d.Delete(ctx, bc.ChatID, int64(prevCard))
			}
		}
		data["browse_card_msg"] = msgID
		if isPhoto {
			data["browse_card_photo"] = true
		} else {
			delete(data, "browse_card_photo")
		}
	}
	bc.SaveState()
	return true
}

// handleBrowseText handles plain text while in the browse scene. The home
// reply keyboard stays visible (cards use inline buttons), so home-menu
// labels must navigate instead of advancing the deck.
func handleBrowseText(bc *engine.BotContext, st *Store, text string) bool {
	// home-menu labels are routed by the central guard in HandleMessage; any
	// other text advances the deck. The next card's send replaces this one in
	// place (engine viewDrop) — a failed send must leave the card on screen,
	// never an empty chat.
	return showNextCard(bc, st)
}

// handleBrowseAction routes act:browse* callbacks.
func handleBrowseAction(bc *engine.BotContext, st *Store, action string) bool {
	switch action {
	case "browse":
		return startBrowse(bc, st)
	case "browse:exit":
		clearBrowseFilters(bc)
		goHome(bc, "🏠 منوی اصلی") // replaces the card in place
		return true
	case "browse:next":
		return browsePass(bc, st)
	case "browse:like":
		return browseReact(bc, st, "like")
	case "browse:super":
		return browseReact(bc, st, "super")
	case "browse:chat":
		return browseDirectChat(bc, st)
	}
	return false
}

func browseTarget(bc *engine.BotContext) (int64, bool) {
	data := dataMap(bc)
	switch v := data["browse_target"].(type) {
	case float64:
		return int64(v), v > 0
	case int64:
		return v, v > 0
	case int:
		return int64(v), v > 0
	}
	return 0, false
}

func browsePass(bc *engine.BotContext, st *Store) bool {
	ctx := engineBG()
	botID := botUUID(bc)
	if target, ok := browseTarget(bc); ok {
		_, _ = st.Repo().InsertLike(ctx, botID, bc.UserID, target, "pass")
	}
	// the next card replaces this one in place; if its send fails the card
	// stays (its buttons keep working) instead of leaving an empty chat
	return showNextCard(bc, st)
}

// keepCardNote replaces the card with a short notice the user must read
// (warnings). The message stays: the next card appears right below it.
func keepCardNote(bc *engine.BotContext, text string) {
	data := dataMap(bc)
	msgID := stateInt(data["browse_card_msg"])
	if msgID == 0 {
		msgID = int(bc.MsgID)
	}
	isPhoto, _ := data["browse_card_photo"].(bool)
	delete(data, "browse_card_msg")
	delete(data, "browse_card_photo")
	// the notice replaces the card in place and stays — stop tracking it
	bc.UntrackView()
	if msgID <= 0 {
		return
	}
	editCardDown(bc, msgID, isPhoto, text)
}

// editCardDown edits a card in place; photo cards must go through caption —
// editMessageText is rejected for media.
func editCardDown(bc *engine.BotContext, msgID int, isPhoto bool, text string) {
	if isPhoto {
		if ce, ok := bc.Sender.(engine.CaptionEditor); ok {
			_ = ce.EditCaption(engineBG(), bc.ChatID, int64(msgID), text, nil)
			return
		}
		// no caption support — leave the photo card as-is
		return
	}
	_ = bc.Sender.Edit(engineBG(), bc.ChatID, int64(msgID), text, nil)
}

func browseReact(bc *engine.BotContext, st *Store, kind string) bool {
	ctx := engineBG()
	botID := botUUID(bc)
	target, ok := browseTarget(bc)
	if !ok {
		goHome(bc, "کارت منقضی شد. دوباره مرور کن.")
		return true
	}

	var cost int
	if kind == "super" {
		cap := bc.PriceInt("superlike_daily_cap", 3)
		supers, _ := st.Repo().CountSuperSince(ctx, botID, bc.UserID, dayStart())
		if supers >= cap {
			keepCardNote(bc, "⚠️ امروز سقف سوپرلایک ("+strconv.Itoa(cap)+") تموم شد.")
			return showNextCard(bc, st)
		}
		cost = bc.PriceInt("superlike_cost", 3) // superlike always costs (kpkchat parity)
	} else {
		likesToday, _ := st.Repo().CountLikesSince(ctx, botID, bc.UserID, dayStart())
		cost = browseLikeCost(bc, hasSubscription(bc, botID), likesToday)
	}
	if cost > 0 {
		ok, err := st.Repo().SpendCoins(ctx, botID, bc.UserID, cost)
		if err != nil || !ok {
			bc.Reply(fmt.Sprintf("💰 سکه کافی نیست! (هزینه: %d سکه)\nاز بخش «💰 سکه» سکه بخر.", cost))
			return true
		}
	}

	inserted, err := st.Repo().InsertLike(ctx, botID, bc.UserID, target, kind)
	if err != nil {
		if cost > 0 {
			_, _ = st.Repo().AddCoins(ctx, botID, bc.UserID, cost)
		}
		bc.Reply("خطا در ثبت واکنش. دوباره تلاش کن.")
		return true
	}
	if !inserted {
		// already reacted to this card earlier
		if cost > 0 {
			_, _ = st.Repo().AddCoins(ctx, botID, bc.UserID, cost)
		}
		keepCardNote(bc, "⚠️ قبلاً به این پروفایل واکنش دادی.")
		return showNextCard(bc, st)
	}

	mutual, _ := st.Repo().HasLiked(ctx, botID, target, bc.UserID)
	if mutual {
		via := "لایک دوطرفه ❤️"
		if kind == "super" {
			via = "سوپرلایک ⭐"
		}
		return connectBrowse(bc, st, target, via)
	}
	if kind == "super" {
		// one-sided superlike: ping the recipient (kpkchat parity)
		if tp, err := st.Profile(ctx, botID, target); err == nil && !tp.IsGhost {
			_, _ = bc.SendToPlatform(tp.Platform, tp.TelegramID, "⭐ کسی به پروفایلت سوپرلایک زد!\nبا مرور پروفایل‌ها می‌تونی پیداش کنی.", 0)
		}
	} else {
		// one-sided plain like: anonymous «someone liked you» prompt with a
		// paid direct-chat button (never names the liker)
		notifyLikeReceived(bc, st, target)
	}
	// the next card replaces this one in place (engine viewDrop)
	return showNextCard(bc, st)
}

// likeNotifyText is the anonymous prompt body; count is how many likes piled
// up before the prompt went out.
func likeNotifyText(count int) string {
	if count > 1 {
		return fmt.Sprintf("💌 %d نفر شمارو لایک کردن!", count)
	}
	return "💌 یکی شمارو لایک کرده!"
}

// likeBackCost is the price of jumping straight into a chat with the liker
// (subscribers chat for free, like every other direct chat).
func likeBackCost(bc *engine.BotContext, botID uuid.UUID) int {
	if hasSubscription(bc, botID) {
		return 0
	}
	return bc.PriceInt("like_notify_chat_cost", 3)
}

// notifyLikeReceived sends the recipient of a plain like one anonymous prompt
// with a «chat with the liker» button. Pending likes are aggregated and the
// prompt is throttled per recipient (like_notify_gap_sec) so a burst of likes
// does not spam the chat. The prompt only carries the liker's user id inside
// the callback data — never a name.
func notifyLikeReceived(bc *engine.BotContext, st *Store, toUserID int64) {
	ctx := engineBG()
	botID := botUUID(bc)
	if bc.PriceInt("like_notify_enabled", 1) == 0 {
		return
	}
	count, latest, lastAt, err := st.Repo().PendingLikeStats(ctx, botID, toUserID)
	if err != nil || count == 0 || latest <= 0 {
		return
	}
	gap := time.Duration(bc.PriceInt("like_notify_gap_sec", 60)) * time.Second
	if gap > 0 && lastAt != nil && time.Since(*lastAt) < gap {
		return // pending rows stay unnotified and ride the next prompt
	}
	recipient, err := st.Profile(ctx, botID, toUserID)
	if err != nil || recipient.IsGhost || recipient.DeactivatedAt != nil {
		return
	}
	cost := likeBackCost(bc, botID)
	label := fmt.Sprintf("💬 چت مستقیم با لایک‌کننده (%d سکه)", cost)
	if cost == 0 {
		label = "💬 چت مستقیم با لایک‌کننده (رایگان)"
	}
	text := likeNotifyText(count) + "\n\nاگه بخوای می‌تونی بی‌واسطه باهاش چت کنی — اسمش رو بهت نمی‌گیم 😉"
	buttons := [][]engine.InlineButton{{
		{Label: label, Callback: fmt.Sprintf("act:likeback:chat:%d", latest)},
	}}
	platform, chatID := recipient.Platform, recipient.TelegramID
	markNotified := func(*telegram.Message) {
		if err := st.Repo().MarkLikesNotified(ctx, botID, toUserID); err != nil {
			log.Printf("[dating] like notify mark %d: %v", toUserID, err)
		}
	}
	if _, err := bc.SendInlineToPlatform(platform, chatID, text, buttons); err != nil {
		// a flapping endpoint must not swallow the prompt: park it on the
		// outbound retry queue and mark the likes only once it lands
		kbd := engine.InlineKeyboardJSON(buttons)
		send := func(c context.Context) (*telegram.Message, error) {
			return bc.SendNowToPlatform(c, platform, chatID, text, kbd, 0)
		}
		enqueuePending("like_notify:"+platform+":"+strconv.FormatInt(chatID, 10), sendWithBudget(send), markNotified)
		return
	}
	markNotified(nil)
}

// handleLikeBackAction completes the prompt: pay like_notify_chat_cost (free
// for subscribers) and drop both users straight into a chat. The liker id
// rides in the callback data, so an old prompt always returns to its own
// liker; failures refund the coins.
func handleLikeBackAction(bc *engine.BotContext, st *Store, action string) bool {
	ctx := engineBG()
	botID := botUUID(bc)
	if denyIfBlocked(bc, st) {
		return true
	}
	if denyIfDeactivated(bc, st, botID) {
		return true
	}

	likerID := int64(0)
	if i := strings.LastIndex(action, ":"); i >= 0 {
		if v, err := strconv.ParseInt(action[i+1:], 10, 64); err == nil {
			likerID = v
		}
	}
	if likerID <= 0 {
		n, latest, _, err := st.Repo().PendingLikeStats(ctx, botID, bc.UserID)
		if err != nil || n == 0 || latest <= 0 {
			bc.Reply("این اعلان قدیمی شده. دوباره از «💘 مرور پروفایل‌ها» سر بزن.")
			return true
		}
		likerID = latest
	}
	likeBack := func(label string) bool {
		bc.Reply(label)
		return true
	}

	me, err := st.Profile(ctx, botID, bc.UserID)
	if err != nil {
		return likeBack("خطا. /start بزن.")
	}
	if me.Status == domain.DatingChatting {
		return likeBack("الان توی یک چت هستی. اول اون چت رو تموم کن، بعد دوباره امتحان کن.")
	}

	cost := likeBackCost(bc, botID)
	refund := func() {
		if cost > 0 {
			_, _ = st.Repo().AddCoins(ctx, botID, bc.UserID, cost)
		}
	}
	if cost > 0 {
		ok, err := st.Repo().SpendCoins(ctx, botID, bc.UserID, cost)
		if err != nil || !ok {
			return likeBack(fmt.Sprintf("💰 سکه کافی نیست! (چت با لایک‌کننده: %d سکه)\nاز بخش «💰 سکه» سکه بخر.", cost))
		}
	}

	liker, err := st.Profile(ctx, botID, likerID)
	if err != nil || liker.IsGhost || liker.DeactivatedAt != nil {
		refund()
		return likeBack("این پروفایل دیگه در دسترس نیست.")
	}
	if blocked, _ := st.IsBlocked(ctx, botID, bc.UserID, likerID); blocked {
		refund()
		return likeBack("امکان وصل شدن به این پروفایل نیست.")
	}
	ok, err := st.ConnectUsers(ctx, botID, bc.UserID, likerID)
	if err != nil || !ok {
		refund()
		return likeBack("این نفر الان به کسی وصل شده. بعداً دوباره سر بزن.")
	}
	// record the reciprocal like so the card never reappears in the deck
	_, _ = st.Repo().InsertLike(ctx, botID, bc.UserID, likerID, "like")

	// the prompt is consumed — drop the message holding the stale button
	if d, ok := bc.Sender.(engine.MessageDeleter); ok && bc.MsgID > 0 {
		_ = d.Delete(ctx, bc.ChatID, bc.MsgID)
	}
	return notifyBrowseConnect(bc, st, likerID, "چت با لایک‌کننده 💬")
}

func browseDirectChat(bc *engine.BotContext, st *Store) bool {
	ctx := engineBG()
	botID := botUUID(bc)
	if denyIfDeactivated(bc, st, botID) {
		return true
	}
	target, ok := browseTarget(bc)
	if !ok {
		goHome(bc, "کارت منقضی شد. دوباره مرور کن.")
		return true
	}
	cost := bc.PriceInt("direct_chat_cost", 5)
	if cost > 0 && !hasSubscription(bc, botID) {
		ok, err := st.Repo().SpendCoins(ctx, botID, bc.UserID, cost)
		if err != nil || !ok {
			bc.Reply(fmt.Sprintf("💰 سکه کافی نیست! (چت مستقیم: %d سکه)\nاز بخش «💰 سکه» سکه بخر.", cost))
			return true
		}
	}
	ok, err := st.ConnectUsers(ctx, botID, bc.UserID, target)
	if err != nil {
		if cost > 0 {
			_, _ = st.Repo().AddCoins(ctx, botID, bc.UserID, cost)
		}
		bc.Reply("خطا در وصل کردن. دوباره تلاش کن.")
		return true
	}
	if !ok {
		if cost > 0 {
			_, _ = st.Repo().AddCoins(ctx, botID, bc.UserID, cost)
		}
		keepCardNote(bc, "⚠️ این نفر الان به کسی وصل شده. بعداً دوباره ببینش.")
		return showNextCard(bc, st)
	}
	// record so the card never reappears
	_, _ = st.Repo().InsertLike(ctx, botID, bc.UserID, target, "like")
	return notifyBrowseConnect(bc, st, target, "چت مستقیم 💬")
}

// connectBrowse completes a mutual like/superlike into a chat.
func connectBrowse(bc *engine.BotContext, st *Store, target int64, via string) bool {
	ctx := engineBG()
	botID := botUUID(bc)
	ok, err := st.ConnectUsers(ctx, botID, bc.UserID, target)
	if err != nil {
		bc.Reply("خطا در وصل کردن. دوباره تلاش کن.")
		return true
	}
	if !ok {
		keepCardNote(bc, "⚠️ این نفر الان به کسی وصل شده.")
		return showNextCard(bc, st)
	}
	return notifyBrowseConnect(bc, st, target, via)
}

// notifyBrowseConnect puts both sides into the chat scene and notifies them.
func notifyBrowseConnect(bc *engine.BotContext, st *Store, target int64, via string) bool {
	ctx := engineBG()
	botID := botUUID(bc)
	text := ttext(bc, "match.browse", "وصل شدید! 🎉") + " (" + via + ")" + humanRules

	targetProfile, err := st.Profile(ctx, botID, target)
	if err == nil {
		_ = st.SetScene(ctx, botID.String(), target, "chat")
		if _, sendErr := bc.SendKBDToPlatform(targetProfile.Platform, targetProfile.TelegramID, text, chatRows); sendErr != nil {
			log.Printf("[dating] browse notify partner %d: %v", targetProfile.TelegramID, sendErr)
		}
	}
	bc.State["scene"] = "chat"
	bc.State["step"] = ""
	data := dataMap(bc)
	delete(data, "browse_target")
	bc.SaveState()
	bc.ReplyKBD(text, chatRows)
	return true
}
