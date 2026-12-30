// Raychat's own icons, added to the kit's set under an "rc-" prefix so they never replace a Sol
// icon. Same grid and stroke as the kit (24px, 1.75px rounded strokes, no fills). Import this
// before /kit/kit.js so icons in the page's own markup find them when they first draw.
import { icons } from '/kit/icons.js';

Object.assign(icons, {
  'rc-mic': ['M12 3.5a2.8 2.8 0 012.8 2.8v5.4a2.8 2.8 0 01-5.6 0V6.3A2.8 2.8 0 0112 3.5z', 'M6.5 11.2a5.5 5.5 0 0011 0', 'M12 16.8v3.7'],
  'rc-mic-off': ['M12 3.5a2.8 2.8 0 012.8 2.8v5.4a2.8 2.8 0 01-5.6 0V6.3A2.8 2.8 0 0112 3.5z', 'M6.5 11.2a5.5 5.5 0 0011 0', 'M12 16.8v3.7', 'M4.5 4.5l15 15'],
  'rc-attach': ['M19 11.3l-7.1 7.1a4.4 4.4 0 01-6.3-6.3l7.4-7.4a2.9 2.9 0 014.2 4.2l-7.3 7.3a1.5 1.5 0 01-2.1-2.1l6.6-6.6'],
  'rc-call': ['M7.4 3.8l2.1 4.3-1.9 1.6a11 11 0 006.7 6.7l1.6-1.9 4.3 2.1-.7 3.1a1.5 1.5 0 01-1.6 1.2C10.6 20.4 3.6 13.4 3.1 6.1a1.5 1.5 0 011.2-1.6z'],
  'rc-call-end': ['M3.4 13.6c4.8-4.3 12.4-4.3 17.2 0l-.8 2.9-4.3-.9-.4-2.4a9 9 0 00-6.2 0l-.4 2.4-4.3.9z'],
  'rc-video-off': ['M5 6.5h8.5A1.5 1.5 0 0115 8v8a1.5 1.5 0 01-1.5 1.5H5A1.5 1.5 0 013.5 16V8A1.5 1.5 0 015 6.5z', 'M15 10.6l4.6-2.7a.5.5 0 01.9.4v7.4a.5.5 0 01-.9.4L15 13.4', 'M3.5 4.5l15 15'],
  'rc-speaker': ['M4 9.5h3.2L12 5.6v12.8l-4.8-3.9H4z', 'M15.3 9a4.2 4.2 0 010 6', 'M17.8 6.5a7.8 7.8 0 010 11'],
  'rc-switch': ['M5 8.5h1.6l1.4-2h8l1.4 2H19a1.5 1.5 0 011.5 1.5v7.5A1.5 1.5 0 0119 19H5a1.5 1.5 0 01-1.5-1.5V10A1.5 1.5 0 015 8.5z', 'M9.2 13.2a3 3 0 015.3-1.2', 'M14.8 14.3a3 3 0 01-5.3 1.2', 'M14.6 10.4v1.8h-1.8', 'M9.4 17.1v-1.8h1.8'],
});
