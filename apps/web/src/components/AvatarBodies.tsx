import type { ReactElement } from "react";
import type { Creature } from "../lib/avatarLooks";

// Original artwork on the same 40 × 40 grid as the classic badges.
// Unpainted paths inherit the agent's colour. All layers live behind the
// expression, including while the agent is thinking, working or waiting.
const cream = "#fff2d2", coral = "#ff6285", dark = "#282440", mint = "#45dc92", gold = "#ffcd47";
const shadow = "#21174738", light = "#ffffff69";

export const BODIES: Record<Creature, { y: number; gap?: number; art: ReactElement }> = {
  bunny: { y: 23.5, art: <>
    <path d="M8 15C1-1 12-5 17 12Q20 11 23 12C27-4 39 0 31 16C42 27 34 38 20 38C5 38-2 26 8 15Z" />
    <path fill={coral} d="M10 14C6 4 10 1 14 12M26 12C30 2 35 4 29 14" />
    <path fill={light} d="M7 21Q9 15 16 15Q11 17 7 21" />
  </> },
  fox: { y: 20.5, art: <>
    <path d="M4 18L3 4Q3 1 6 3L15 9Q20 7 25 9L34 3Q37 1 37 4L36 18L39 25Q38 31 20 38Q2 31 1 25Z" />
    <path fill={dark} d="M6 7L13 12L7 16M34 7L27 12L33 16" />
    <path fill={cream} d="M1 25Q11 24 20 35Q29 24 39 25Q39 31 20 38Q1 31 1 25" />
  </> },
  dino: { y: 21.5, art: <>
    <path fill={gold} d="M8 16L6 5Q6 3 9 4L16 8L22 1Q24 0 25 3L27 9L35 7Q38 6 37 9L34 17Z" />
    <path d="M3 26Q3 9 19 8Q35 7 36 25Q38 38 21 38Q1 38 3 26Z" />
    <path fill={cream} d="M9 36Q18 30 31 36Q21 40 9 36" />
    <path fill={shadow} d="M5 23L9 25L5 27M34 23L30 25L34 27" />
  </> },
  planet: { y: 17.5, gap: 5.2, art: <>
    <path fill="none" stroke={gold} strokeWidth="3" d="M3 32C-5 23 31 2 37 10" />
    <circle cx="20" cy="20" r="15.5" />
    <path fill={light} d="M7 12Q11 5 20 5L25 6Q16 11 7 12M19 35Q28 32 34 25Q29 36 19 35" />
    <path fill="none" stroke={gold} strokeWidth="3.4" strokeLinecap="round" d="M37 10C45 18 6 40 3 32" />
  </> },
  bot: { y: 21, art: <>
    <path fill={dark} d="M18 5H22V13H18ZM1 17H39V28H1Z" />
    <circle cx="20" cy="5" r="4" fill={gold} />
    <rect x="5" y="10" width="30" height="26" rx="8" />
    <path fill={light} d="M9 16Q9 12 14 12H24Q27 12 27 14Z" />
    <path fill={mint} d="M12 31H19V33H12Z" />
    <path fill={gold} d="M21 31H25V33H21Z" />
  </> },
  pudding: { y: 24, art: <>
    <path d="M3 31L8 13C10 6 30 6 32 13L37 31Q39 38 20 38T3 31Z" />
    <path fill="#9f492a" d="M7 16C7 6 32 6 33 17C28 14 31 22 26 19C21 14 21 18 16 16C11 13 10 20 7 16" />
    <path stroke="#19794b" strokeWidth="2" fill="none" d="M20 7Q21 2 26 2" />
    <circle cx="18" cy="7" r="5" fill="#ef3251" />
    <circle cx="16" cy="5.5" r="1.4" fill={light} />
    <path fill={shadow} d="M3 31Q20 37 37 31Q39 38 20 38T3 31" />
  </> },
  sprout: { y: 24, art: <>
    <path fill="#169762" d="M19 15Q7 16 5 3Q17 2 20 10Q23 1 36 1Q34 13 22 14V17H19" />
    <path fill={mint} d="M20 13Q23 1 36 1L20 13" />
    <path d="M4 25Q4 12 20 12T36 25Q37 38 20 38T4 25" />
    <path fill={light} d="M8 21Q8 15 17 15L8 21" />
  </> },
  axolotl: { y: 21, gap: 5, art: <>
    <path fill={coral} d="M12 31C0 35-2 27 6 25C-3 24 0 15 7 19C-3 8 7 6 12 14M28 31C40 35 42 27 34 25C43 24 40 15 33 19C43 8 33 6 28 14" />
    <rect x="6" y="8" width="28" height="27" rx="12" />
    <path fill={light} d="M10 16Q12 10 20 10L10 16" />
  </> },
  bee: { y: 21, gap: 5.3, art: <>
    <path fill="#92def8" d="M10 33C-6 35 1 11 9 22M30 33C46 35 39 11 31 22" />
    <path stroke={dark} strokeWidth="2" fill="none" d="M15 13L10 5M25 13L30 5" />
    <g fill={dark}><circle cx="10" cy="5" r="3"/><circle cx="30" cy="5" r="3"/></g>
    <rect x="6" y="8" width="28" height="30" rx="14" />
    <path fill={dark} d="M11 11Q20 7 29 11L31 14Q20 10 9 14M8 31Q20 34 32 31L29 35Q20 38 11 35" />
  </> },
  whale: { y: 22, gap: 5.4, art: <>
    <path fill="#58d6fc" d="M18 13C20 4 8 10 10 4Q14 0 20 8C24-2 32 3 28 7Q21 6 21 13" />
    <path d="M2 24Q2 10 18 10Q30 10 32 24Q36 25 38 19Q42 38 18 37Q2 37 2 24" />
    <path fill={cream} d="M4 31Q23 37 37 27C33 39 11 41 4 31" />
    <path fill={light} d="M6 20Q6 14 15 13L6 20" />
  </> },
  shroom: { y: 25.5, gap: 5, art: <>
    <path d="M8 20Q5 38 20 38T32 20Z" />
    <path fill={light} d="M8 20Q5 38 20 38T32 20Z" />
    <path d="M2 15C4 7 12 2 20 2S36 7 38 15Q40 22 29 19Q20 17 11 19Q0 22 2 15" />
    <g fill={cream}><circle cx="9" cy="13" r="3"/><circle cx="20" cy="8" r="4.5"/><circle cx="31" cy="13" r="3"/></g>
  </> },
  toast: { y: 21, art: <>
    <path stroke="#b25b2a" strokeWidth="3.4" strokeLinejoin="round" d="M7 19C-4 8 10 4 20 4S44 8 33 19V32Q33 36 29 36H11Q7 36 7 32Z" />
    <path fill={cream} d="M11 8Q19 4 26 8L20 14Z" />
    <path fill={gold} d="M14 7L23 5L26 11L17 13Z" />
  </> },
  jelly: { y: 18, art: <>
    <path d="M3 22Q3 3 20 3T37 22C37 25 33 25 35 31C38 37 30 39 28 33C25 27 27 37 21 38C14 39 17 29 13 32C9 40 2 37 5 30Q7 26 3 22" />
    <path fill={light} d="M7 14Q9 5 21 6Q14 8 7 14M5 28Q12 24 16 28Q20 30 24 28Q28 25 34 28Q28 28 27 31Q22 34 15 31Q9 27 5 31" />
  </> },
  pup: { y: 21, gap: 5, art: <>
    <rect x="5" y="6" width="30" height="31" rx="14" />
    <path fill="#613b38" d="M13 8C3-2 0 13 1 22Q4 31 9 21M27 8C37-2 40 13 39 22Q36 31 31 21" />
    <path fill={cream} d="M15 6Q20 4 25 6L20 15Z" />
    <path fill={light} d="M11 35Q20 30 29 35Q20 39 11 35" />
  </> },
  ufo: { y: 16.5, gap: 5, art: <>
    <path d="M6 24V18Q6 3 20 3T34 18V24Z" />
    <path fill={light} d="M9 13Q11 5 21 5L9 13" />
    <path fill={dark} d="M7 26H33Q33 37 20 37T7 26" />
    <path d="M6 23Q20 28 34 23C50 30 28 33 20 33S-10 30 6 23" />
    <g fill={gold}><circle cx="9" cy="28" r="1.8"/><circle cx="20" cy="30" r="1.8"/><circle cx="31" cy="28" r="1.8"/></g>
  </> },
  peach: { y: 22, art: <>
    <path fill="#279458" d="M20 13Q18 0 35 2Q32 14 20 13" />
    <path d="M20 12C3-1-12 28 20 38C52 28 37-1 20 12" />
    <path fill={shadow} d="M18 10Q23 10 27 9Q21 12 20 17Z" />
    <path fill={light} d="M6 19Q5 12 13 12L6 19" />
  </> },
  cub: { y: 21, art: <>
    <circle cx="9" cy="10" r="7.5"/><circle cx="31" cy="10" r="7.5"/>
    <g fill={cream}><circle cx="9" cy="10" r="4"/><circle cx="31" cy="10" r="4"/></g>
    <rect x="3" y="7" width="34" height="30" rx="15" />
    <path fill={light} d="M14 9L18 14L19 9L23 13L25 9" />
  </> },
  flame: { y: 24, gap: 5.2, art: <>
    <path d="M6 12Q7 17 11 16Q18 11 15 1Q26 3 29 15L34 9C34 18 40 21 36 29C31 42 8 42 4 29Q1 22 6 12" />
    <path fill={gold} d="M8 35Q12 36 15 31L17 35L22 30Q24 36 32 35Q20 43 8 35" />
  </> },
};
