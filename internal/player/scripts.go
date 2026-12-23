package player

import (
	"os"
	"path/filepath"
	"strings"
)

// The two Lua scripts below are adapted from reanime
// (https://github.com/vashhdev/reanime, MIT License) for Kamui. They are
// loaded by mpv with --script=<path>; the only functional change is the
// user-data property name ("kamui").

// SubPickerScript picks a full English subtitle track over partial or
// signs-only tracks when mpv opens a file in sub mode.
const SubPickerScript = `-- adapted from reanime (MIT): pick full English subtitles over partial tracks
local partial = {"episode name", "episode title", "sign", "song", "forced", "karaoke", "dubtitle"}

local function is_partial(t)
    if t.forced then return true end
    local title = (t.title or ""):lower()
    for _, word in ipairs(partial) do
        if title:find(word, 1, true) then return true end
    end
    return false
end

local function is_english(t)
    local lang = (t.lang or ""):lower()
    return lang == "eng" or lang == "en" or lang:sub(1, 3) == "en-"
end

-- runs after a file opens and before mpv selects its tracks. file-local, so each
-- episode in a playlist gets its own pick
mp.add_hook("on_preloaded", 50, function()
    if mp.get_property("options/sid") ~= "auto" then return end
    local best
    for _, t in ipairs(mp.get_property_native("track-list") or {}) do
        if t.type == "sub" and is_english(t) and not is_partial(t)
                and (not best or (t.default and not best.default)) then
            best = t
        end
    end
    if best then mp.set_property("file-local-options/sid", tostring(best.id)) end
end)
`

// ChapterSkipperScript jumps past opening and ending chapters (and previews),
// and lets Tab skip by hand. Files without chapters play straight through.
const ChapterSkipperScript = `-- adapted from reanime (MIT): skip openings, and endings and previews (to an extra
-- after the ending if there is one, else to the next episode).
-- Tab skips by hand: to the next chapter, or 85s (an opening) in files without them.
-- titles seen on reanime's files: "Opening Song", "Intro", "To Be Continued & Ending
-- Song", "Credits", "On The Next episode". whole words only, so "Introduction" stays.
-- "Intro" is an opening only in files that name no chapter "Opening" or "OP": some
-- (Jujutsu Kaisen) call the story before the opening "Intro". openings are matched
-- before endings, so "Opening Credits" is an opening
local OPENING = {"opening", "op%d*"}
local INTRO = {"intro"}
local ENDING = {"ending", "credits", "outro", "ed%d*", "preview", "next episode", "next time"}
local KEY, BY_HAND, NEAR = "TAB", 85, 150

local function matches(title, words)
    title = (title or ""):lower()
    for _, w in ipairs(words) do
        if title:find("%f[%w]" .. w .. "%f[%W]") then return true end
    end
    return false
end

local kinds, kinds_of = {}, nil     -- chapter number -> "opening" / "ending", for a file

local function classify(path)
    if kinds_of == path then return kinds end
    local list, named = mp.get_property_native("chapter-list") or {}, false
    kinds, kinds_of = {}, path
    for i, c in ipairs(list) do
        if matches(c.title, OPENING) then
            kinds[i - 1], named = "opening", true
        elseif matches(c.title, ENDING) then
            kinds[i - 1] = "ending"
        end
    end
    for i, c in ipairs(list) do
        if not named and not kinds[i - 1] and matches(c.title, INTRO) then
            kinds[i - 1] = "opening"
        end
    end
    return kinds
end

local at, opened        -- the chapter playing now, and the file it started in
local waiting = false   -- reached an ending before the next episode was queued
local seeking, settled = false, 0

local function next_episode()
    local pos = mp.get_property_number("playlist-pos", 0)
    waiting = pos + 1 >= mp.get_property_number("playlist-count", 0)
    if not waiting then
        mp.msg.info("ending: next episode")
        mp.osd_message("skipped the ending  (< to go back)", 3)
        mp.command("playlist-next")
    end
end

-- past chapter ch to the next one that isn't an opening, ending or preview (after an
-- ending that keeps extras like Jujutsu Kaisen's "Juju Stroll"), else to the next
-- episode once only endings and previews are left
local function skip_from(path, ch, hint)
    local list, kinds = mp.get_property_native("chapter-list") or {}, classify(path)
    local skipped = list[ch + 1] and list[ch + 1].title or "to the next chapter"
    for j = ch + 1, #list - 1 do
        if not kinds[j] then
            mp.osd_message("skipped " .. skipped .. hint, 3)
            return mp.commandv("seek", list[j + 1].time, "absolute+exact")
        end
    end
    for j = math.max(ch, 0), #list - 1 do
        if kinds[j] == "ending" then return next_episode() end
    end
end

local function check()
    local path, ch = mp.get_property("path"), mp.get_property_number("chapter")
    local key = path and ch and (path .. "#" .. ch)
    if key == at then return end
    at, waiting = key, false
    if not key then return end
    local list = mp.get_property_native("chapter-list") or {}
    local c, what, first = list[ch + 1], classify(path)[ch], opened ~= path
    opened = path
    if not (c and what) then return end
    -- skip a chapter playback runs into, or the one a file opens in (a resume). never
    -- one the viewer seeks or jumps to (PgDn back to an opening plays it), but rewind
    -- to before it and it is skipped again
    local pos = mp.get_property_number("time-pos")
    local by_seek = seeking or mp.get_time() - settled < 0.5
    if not first and (by_seek or (pos and pos > c.time + 2)) then return end
    mp.msg.info("skipped " .. c.title)
    skip_from(path, ch, what == "opening" and "  (PgDn to watch it)" or "")
end

-- by hand: past the chapter playing (and any opening, ending or preview right after
-- it), unless the next chapter is far off or there are none: then an opening's worth
mp.add_key_binding(KEY, "skip", function()
    local path, ch = mp.get_property("path"), mp.get_property_number("chapter", -1)
    local pos = mp.get_property_number("time-pos")
    if not (path and pos) then return end
    local list = mp.get_property_native("chapter-list") or {}
    local c, after = list[ch + 1], list[ch + 2]
    if classify(path)[ch] or (after and after.time - pos <= NEAR) then
        mp.msg.info("skip key: " .. (c and c.title or "start"))
        skip_from(path, ch, "")
    else
        mp.msg.info("skip key: " .. BY_HAND .. "s")
        mp.osd_message("skipped " .. BY_HAND .. "s", 2)
        mp.commandv("seek", BY_HAND, "relative+exact")
    end
end)

mp.register_event("seek", function() seeking = true end)
mp.register_event("playback-restart", function() seeking, settled = false, mp.get_time() end)
-- where the ending starts, so Kamui can count quitting during it as watched
mp.register_event("file-loaded", function()
    local path, start = mp.get_property("path"), 0
    for i, c in ipairs(mp.get_property_native("chapter-list") or {}) do
        if classify(path)[i - 1] == "ending" then start = c.time break end
    end
    mp.set_property_native("user-data/kamui/ending", start)
    check()
end)
mp.observe_property("chapter", "number", check)
mp.observe_property("playlist-count", "number", function()
    if waiting then next_episode() end
end)
`

// defaultScriptDir is where the mpv helper scripts are cached.
func defaultScriptDir() string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Join(base, "kamui")
}

// EnsureScript writes source to cacheDir/name when it is missing or changed
// and returns its path. An empty string means the script could not be
// written; mpv then simply runs without it.
func EnsureScript(cacheDir, name, source string) string {
	cacheDir = strings.TrimSpace(cacheDir)
	if cacheDir == "" || name == "" || strings.ContainsAny(name, `/\`) {
		return ""
	}
	path := filepath.Join(cacheDir, name)
	if old, err := os.ReadFile(path); err == nil && string(old) == source {
		return path
	}
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return ""
	}
	tmp, err := os.CreateTemp(cacheDir, ".script-*.tmp")
	if err != nil {
		return ""
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(source); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return ""
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return ""
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return ""
	}
	return path
}
