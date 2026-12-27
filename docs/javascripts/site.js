// A click on a picture, or on a link to one, shows it large. Another click, or Esc, closes it.
document.addEventListener("click", event => {
  if (event.button || event.metaKey || event.ctrlKey || event.shiftKey) return;     // to open the link in a new tab
  const link = event.target.closest?.("a"), picture = event.target.closest?.(".md-content img");
  const isLinkToPicture = link && /\.(webp|jpg|png)$/.test(link.pathname);
  if (link ? !isLinkToPicture : !picture) return;
  event.preventDefault();
  const box = document.createElement("dialog"), large = document.createElement("img");
  box.className = "large";
  large.src = link ? link.href : picture.currentSrc || picture.src;
  large.alt = link ? link.textContent : picture.alt;
  large.onload = () => { box.scrollLeft = (box.scrollWidth - box.clientWidth) / 2; };     // it's wider than a phone
  box.setAttribute("aria-label", large.alt || "Picture");
  box.append(large);
  box.addEventListener("click", () => box.close());
  box.addEventListener("close", () => box.remove());
  document.body.append(box);
  box.showModal();
});
