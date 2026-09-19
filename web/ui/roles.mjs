export const roles = {
  civilian: {
    name: "Мирный",
    x: 56,
    y: 25,
    color: "blue",
    text: "Обсуждает подозрения и голосует вместе с городом.",
  },
  mafia: {
    name: "Мафия",
    x: 420,
    y: 25,
    color: "red",
    text: "Ночью участвует в командном выборе цели мафии.",
  },
  don: {
    name: "Дон мафии",
    x: 785,
    y: 25,
    color: "gold",
    text: "Играет за мафию. Возможность проверки комиссара зависит от правил партии.",
  },
  doctor: {
    name: "Доктор",
    x: 1152,
    y: 25,
    color: "green",
    text: "Ночью выбирает, кого лечить. Ограничения лечения заданы правилами партии.",
  },
  detective: {
    name: "Комиссар",
    x: 56,
    y: 518,
    color: "blue",
    text: "Ночью проверяет игрока. Результат проверки зависит от выбранных правил.",
  },
  maniac: {
    name: "Маньяк",
    x: 420,
    y: 518,
    color: "red",
    text: "Самостоятельная сторона. Ночью выбирает цель атаки.",
  },
  kamikaze: {
    name: "Камикадзе",
    x: 785,
    y: 518,
    color: "orange",
    text: "При предусмотренном правилами выбытии может выбрать цель ответного действия.",
  },
  immortal: {
    name: "Бессмертный",
    x: 1152,
    y: 518,
    color: "violet",
    text: "Защищён от определённых ночных атак. Область защиты и заряды заданы правилами.",
  },
};
export function roleCard(role, size = "mini") {
  const box = document.createElement("div");
  const r = roles[role];
  box.className = `role-card ${size} ${r ? "role-" + role : "card-back"}`;
  box.setAttribute("role", "img");
  box.setAttribute("aria-label", r?.name || "Роль скрыта");
  if (r) {
    const art = document.createElement("img");
    art.src = "/ui/assets/roles.png";
    art.alt = "";
    art.draggable = false;
    art.className = "card-sheet";
    box.append(art);
    if (size !== "mini") {
      const title = document.createElement("span");
      title.className = "role-title";
      title.textContent = r.name;
      box.append(title);
    }
  } else {
    const mark = document.createElement("span");
    mark.className = "card-monogram";
    mark.textContent = "M";
    box.append(mark);
    const caption = document.createElement("span");
    caption.className = "back-caption";
    caption.textContent = "MAFIA";
    box.append(caption);
  }
  return box;
}
