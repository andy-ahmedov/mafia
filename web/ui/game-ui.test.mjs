import test from "node:test";
import assert from "node:assert/strict";
import { clockText, decisionLabel } from "./game-ui.mjs";

test("the display distinguishes explicit pass, timeout, draft and inactive player", () => {
  assert.equal(decisionLabel({ decision: { reason: "pass" } }), "Пропустил");
  assert.equal(
    decisionLabel({ decision: { reason: "timeout_no_vote" } }),
    "Время истекло",
  );
  assert.equal(
    decisionLabel({ decision: { reason: "confirmed", target: 3 }, draft: 3 }),
    "Подтвердил",
  );
  assert.equal(
    decisionLabel({ draft: 0, active: true }),
    "Выбран пропуск · не подтверждён",
  );
  assert.equal(
    decisionLabel({ draft: 3, active: true }),
    "Цель выбрана · подтвердите",
  );
  assert.equal(decisionLabel({ active: false }), "Сейчас не участвует");
});
test("countdown rounds up, never shows negative time, and supports long discussion", () => {
  assert.equal(clockText(1), "00:01");
  assert.equal(clockText(60000), "01:00");
  assert.equal(clockText(-100), "00:00");
  assert.equal(clockText(1800000), "30:00");
});
