import { gsap } from 'gsap';

// 非表示タブはrequestAnimationFrame停止, 即時反映
export function motionDuration(seconds: number): number {
	return document.hidden || window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : seconds;
}

type Variant = 'fade' | 'pop' | 'rise' | 'slide';

const from: Record<Variant, gsap.TweenVars> = {
	fade: { autoAlpha: 0 },
	pop: { autoAlpha: 0, scale: 0.96, y: 8 },
	rise: { autoAlpha: 0, y: 12 },
	slide: { autoAlpha: 0, x: 24 },
};

// <Transition :css="false">のフック
export function useMotion(variant: Variant = 'fade') {
	return {
		onEnter(el: Element, done: () => void) {
			gsap.fromTo(el, from[variant], {
				autoAlpha: 1,
				scale: 1,
				x: 0,
				y: 0,
				duration: motionDuration(0.22),
				ease: 'power2.out',
				onComplete: done,
			});
		},
		onLeave(el: Element, done: () => void) {
			gsap.to(el, { ...from[variant], duration: motionDuration(0.16), ease: 'power2.in', onComplete: done });
		},
	};
}

// 完了後transform除去, 行のstacking context回避
export function staggerIn(targets: gsap.TweenTarget): void {
	gsap.fromTo(
		targets,
		{ autoAlpha: 0, y: 6 },
		{ autoAlpha: 1, y: 0, duration: motionDuration(0.25), stagger: motionDuration(0.03), ease: 'power2.out', clearProps: 'transform' },
	);
}
