"use strict";

function mountChoiceMenu(root, initial, onChange) {
  const trigger = root.querySelector("[aria-haspopup='listbox']");
  const menu = root.querySelector("[role='listbox']");
  const options = [...menu.querySelectorAll("[role='option']")];
  const label = trigger.querySelector("[data-choice-label]");
  const scrollArea = root.closest("main");
  const gap = 7;
  let selected = options.find((option) => option.dataset.choice === initial) || options[0];

  function renderSelection() {
    options.forEach((option) => option.setAttribute("aria-selected", String(option === selected)));
    label.textContent = selected.querySelector("[data-choice-label]").textContent;
  }

  function close(restoreFocus) {
    if (menu.hidden) return;
    if (restoreFocus) trigger.focus({ preventScroll: true });
    menu.hidden = true;
    trigger.setAttribute("aria-expanded", "false");
  }

  function placeMenu() {
    if (menu.hidden) return;
    const anchor = trigger.getBoundingClientRect();
    const scrollRect = scrollArea && /auto|scroll/.test(getComputedStyle(scrollArea).overflowY)
      ? scrollArea.getBoundingClientRect()
      : null;
    const topEdge = Math.max(gap, scrollRect?.top ?? 0);
    const bottomEdge = Math.min(innerHeight - gap, scrollRect?.bottom ?? innerHeight);
    if (anchor.bottom <= topEdge || anchor.top >= bottomEdge) {
      close(false);
      return;
    }
    const below = bottomEdge - anchor.bottom - gap;
    const above = anchor.top - topEdge - gap;
    const needed = menu.scrollHeight + menu.offsetHeight - menu.clientHeight;
    const opensAbove = below < needed && above > below;
    const height = Math.min(needed, Math.max(44, opensAbove ? above : below));
    const menuTop = opensAbove ? anchor.top - gap - height : anchor.bottom + gap;
    const menuLeft = Math.max(gap, Math.min(anchor.left, innerWidth - gap - menu.offsetWidth));
    menu.dataset.side = opensAbove ? "above" : "below";
    menu.style.setProperty("--choice-height", height + "px");
    menu.style.setProperty("--choice-top", Math.max(topEdge, Math.min(menuTop, bottomEdge - height)) + "px");
    menu.style.setProperty("--choice-left", menuLeft + "px");
  }

  function focusOption(option) {
    option.focus({ preventScroll: true });
    const viewport = menu.getBoundingClientRect();
    const item = option.getBoundingClientRect();
    if (item.top < viewport.top) menu.scrollTop += item.top - viewport.top;
    else if (item.bottom > viewport.bottom) menu.scrollTop += item.bottom - viewport.bottom;
  }

  function open() {
    menu.hidden = false;
    trigger.setAttribute("aria-expanded", "true");
    placeMenu();
    if (!menu.hidden) focusOption(selected);
  }

  function choose(option) {
    const changed = option !== selected;
    selected = option;
    renderSelection();
    close(true);
    if (changed) onChange(option.dataset.choice);
  }

  trigger.addEventListener("click", () => { if (menu.hidden) open(); else close(true); });
  trigger.addEventListener("keydown", (event) => {
    if (event.key !== "ArrowDown" && event.key !== "ArrowUp") return;
    event.preventDefault();
    open();
  });
  menu.addEventListener("keydown", (event) => {
    const current = Math.max(0, options.indexOf(document.activeElement));
    const targets = {
      ArrowDown: Math.min(options.length - 1, current + 1),
      ArrowUp: Math.max(0, current - 1),
      Home: 0,
      End: options.length - 1,
    };
    if (Object.hasOwn(targets, event.key)) {
      event.preventDefault();
      focusOption(options[targets[event.key]]);
    } else if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      choose(options[current]);
    } else if (event.key === "Escape" || (event.key === "Tab" && event.shiftKey)) {
      event.preventDefault();
      close(true);
    }
  });
  options.forEach((option) => option.addEventListener("click", () => choose(option)));
  root.addEventListener("focusout", (event) => {
    if (!root.contains(event.relatedTarget)) close(false);
  });
  document.addEventListener("pointerdown", (event) => {
    if (!root.contains(event.target)) close(false);
  });
  document.addEventListener("scroll", placeMenu, { capture: true, passive: true });
  window.addEventListener("resize", placeMenu);
  renderSelection();
}
