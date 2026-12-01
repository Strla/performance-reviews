// Waits until the page's animations and transitions have run, such as a menu's or a dialog's opening. Base UI
// starts a transition on the frame after the element appears, so two frames pass first.
export async function animationsDone() {
  await new Promise(requestAnimationFrame)
  await new Promise(requestAnimationFrame)
  await Promise.allSettled(document.getAnimations().map((animation) => animation.finished))
}
