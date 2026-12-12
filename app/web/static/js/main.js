// Wires the views to the chosen trader. The user id comes from ?user=, then
// from the last session, so a link opens a trader's dashboard directly.

import { listRules } from "./api.js";
import { STORAGE_KEYS, USER_ID_MAX_LENGTH } from "./config.js";
import { AlertFeed } from "./alerts-view.js";
import { isDemoRule } from "./demo.js";
import { RuleForm } from "./rule-form.js";
import { RulesView } from "./rules-view.js";

const USER_QUERY_PARAM = "user";
const DEFAULT_USER = "trader-1";

const userForm = document.querySelector("#user-form");
const userInput = document.querySelector("#user-id");
const rulesError = document.querySelector("#rules-error");
userInput.maxLength = USER_ID_MAX_LENGTH;

let user = new URLSearchParams(location.search).get(USER_QUERY_PARAM)
  ?? localStorage.getItem(STORAGE_KEYS.userId)
  ?? DEFAULT_USER;
const getUser = () => user;

const rules = new RulesView(document.querySelector("#rules"), { getUser });
const feed = new AlertFeed(document.querySelector("#alerts"), { onAlerts: (alerts) => rules.noteAlerts(alerts) });
const form = new RuleForm(document.querySelector("#new-rule"), {
  getUser,
  getLatestPrice: (symbol) => feed.latestPrice(symbol),
  onCreated: (rule, options) => {
    rules.add(rule, options);
    form.flashSaved(rule);
  },
  replaceDemo: (name) => rules.deleteWhere((r) => r.name === name),
  clearDemos: async () => {
    const removed = await rules.deleteWhere(isDemoRule);
    form.flash(removed ? `Removed ${removed} demo ${removed === 1 ? "alert" : "alerts"}.` : "No demo alerts to remove.");
  },
});

async function switchUser(next) {
  user = next;
  userInput.value = next;
  localStorage.setItem(STORAGE_KEYS.userId, next);
  const url = new URL(location.href);
  url.searchParams.set(USER_QUERY_PARAM, next);
  history.replaceState(null, "", url);
  rulesError.hidden = true;
  rules.setLoading();
  try {
    rules.setRules(await listRules(next));
  } catch (err) {
    rules.setRules([]);
    rulesError.textContent = err.message;
    rulesError.hidden = false;
  }
  feed.start(next);
}

userForm.addEventListener("submit", (e) => {
  e.preventDefault();
  const next = userInput.value.trim();
  if (next && next !== user) switchUser(next);
});

switchUser(user);
