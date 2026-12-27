/** 播放器自带的道具，所有图层角色共用；角色包里有同名部件时用角色自己的。 */
import type { LayerPart } from "./format";

export const PROPS: Readonly<Record<string, LayerPart>> = {
	laptop: {
		box: [137.8, 169.5, 66.4, 59.7],
		svg: '<defs><linearGradient id="lp" gradientUnits="userSpaceOnUse" x1="0" y1="171" x2="0" y2="208"><stop offset="0" stop-color="#d5deea"/><stop offset="0.08" stop-color="#f0f4f9"/><stop offset="0.16" stop-color="#c6d1df"/><stop offset="1" stop-color="#a5b3c6"/></linearGradient></defs><path d="M141 174C141.1 172.77 142.67 172.33 143.5 171.5C161.83 171.5 180.17 171.5 198.5 171.5C199.33 172.33 200.9 172.77 201 174C201.79 183.89 202.33 210 203 228C181.67 228 160.33 228 139 228C139.67 210 140.21 183.89 141 174Z" fill="url(#lp)"/><path d="M140.5 176.99C140.34 179.06 140.18 181.02 140.03 183.18C139.88 185.35 139.74 187.21 139.62 189.38C139.5 191.55 139.42 193.41 139.36 195.58C139.29 197.76 139.27 199.62 139.25 201.79C139.22 203.96 139.22 205.93 139.2 208C139.2 208 139.2 208 139.2 208C139.33 205.93 139.46 203.97 139.59 201.8C139.72 199.64 139.83 197.78 139.94 195.61C140.05 193.44 140.14 191.58 140.23 189.41C140.32 187.24 140.4 185.38 140.48 183.21C140.56 181.04 140.63 179.07 140.7 177.01C140.63 177 140.57 177 140.5 176.99Z" fill="#7f8ea3"/><path d="M201.3 177.01C201.37 179.07 201.44 181.04 201.52 183.21C201.6 185.38 201.68 187.24 201.77 189.41C201.86 191.58 201.95 193.44 202.06 195.61C202.17 197.78 202.28 199.64 202.41 201.8C202.54 203.97 202.67 205.93 202.8 208C202.8 208 202.8 208 202.8 208C202.78 205.93 202.78 203.96 202.75 201.79C202.73 199.62 202.71 197.76 202.64 195.58C202.58 193.41 202.5 191.55 202.38 189.38C202.26 187.21 202.12 185.35 201.97 183.18C201.82 181.02 201.66 179.06 201.5 176.99C201.43 177 201.37 177 201.3 177.01Z" fill="#7f8ea3"/><path d="M141.23 174.1C142.77 173.28 144.05 172.02 145.84 171.64C147.91 171.19 150.51 171.56 153.03 171.56C155.54 171.56 157.7 171.59 160.21 171.61C162.73 171.64 164.89 171.67 167.4 171.68C169.92 171.7 172.08 171.7 174.6 171.68C177.11 171.67 179.27 171.63 181.79 171.61C184.3 171.59 186.46 171.55 188.97 171.55C191.49 171.56 194.09 171.18 196.16 171.63C197.95 172.01 199.24 173.28 200.78 174.1C200.93 174.03 201.07 173.97 201.22 173.9C199.54 172.97 198.14 171.57 196.17 171.11C194.03 170.6 191.49 171.02 188.97 171C186.46 170.99 184.3 171.02 181.78 171.03C179.27 171.05 177.11 171.08 174.59 171.09C172.08 171.1 169.92 171.1 167.41 171.09C164.89 171.08 162.73 171.05 160.22 171.03C157.7 171.02 155.54 170.99 153.03 171C150.51 171.01 147.97 170.59 145.83 171.1C143.86 171.57 142.46 172.96 140.77 173.9C140.92 173.97 141.08 174.03 141.23 174.1Z" fill="#7f8ea3"/><path d="M171 180Q172.6 188.400 181 190Q172.600 191.600 171 200Q169.400 191.600 161 190Q169.400 188.400 171 180Z" fill="#fff" opacity=".9"/><path d="M149.73 175.95C149.26 177.93 148.77 179.8 148.32 181.89C147.86 183.97 147.46 185.75 147.13 187.85C146.8 189.96 146.62 191.78 146.42 193.9C146.23 196.03 146.14 197.97 146 200C146 200 146 200 146 200C146.53 198.03 147.07 196.17 147.58 194.1C148.08 192.02 148.5 190.24 148.87 188.15C149.24 186.05 149.44 184.23 149.68 182.11C149.93 180 150.08 178.07 150.27 176.05C150.09 176.02 149.91 175.98 149.73 175.95Z" fill="#ffffff" opacity="0.5"/>',
	},
	sweat: {
		box: [211.5, 70.8, 10.1, 13.7],
		svg: '<defs><linearGradient id="sw" gradientUnits="userSpaceOnUse" x1="0" y1="72" x2="0" y2="83"><stop offset="0" stop-color="#d8f2ff"/><stop offset="1" stop-color="#74c1ee"/></linearGradient></defs><path d="M216 72C217.17 73.67 218.8 75.51 219.5 77C220.03 78.12 220.44 79.45 220 80.5C219.56 81.55 218.14 82.83 217 83C215.86 83.18 214.17 82.38 213.5 81.5C212.84 80.63 212.89 79.19 213.2 78C213.64 76.34 215.07 74 216 72Z" fill="url(#sw)"/><path d="M213.23 78C213.19 78.54 213.09 79.06 213.1 79.62C213.12 80.2 213.07 80.79 213.32 81.29C213.57 81.79 214.06 82.17 214.55 82.5C215.03 82.82 215.54 83.1 216.11 83.15C216.68 83.21 217.29 83.08 217.79 82.82C218.29 82.56 218.58 82.08 218.97 81.66C219.35 81.24 219.66 80.82 220 80.4C220 80.4 220 80.4 220 80.4C219.61 80.78 219.26 81.16 218.84 81.54C218.42 81.91 218.07 82.34 217.61 82.55C217.15 82.76 216.69 82.81 216.2 82.74C215.7 82.67 215.23 82.41 214.78 82.13C214.34 81.85 213.91 81.58 213.66 81.14C213.41 80.7 213.42 80.16 213.37 79.62C213.32 79.07 213.37 78.54 213.37 78C213.32 78 213.28 78 213.23 78Z" fill="#4c93c4"/>',
	},
	z: {
		box: [223.5, 81.5, 15.1, 15.1],
		svg: '<path d="M226 84H236L226 94H236" fill="none" stroke="#7f8fc0" stroke-width="2.600" stroke-linecap="round" stroke-linejoin="round"/>',
	},
	dot: {
		box: [-3.9, -3.9, 7.7, 7.7],
		svg: '<circle cx="0" cy="0" r="2.600" fill="#d99a3e"/>',
	},
	petal0: {
		box: [-5.2, -6.2, 10.4, 12.4],
		svg: '<defs><linearGradient id="ptffd3dc" gradientUnits="userSpaceOnUse" x1="0" y1="-5" x2="0" y2="5"><stop offset="0" stop-color="#ffd3dc"/><stop offset="1" stop-color="#f590a8"/></linearGradient></defs><path d="M0 5C-1.2 3.83 -3.04 2.9 -3.6 1.5C-4.16 0.1 -3.62 -1.86 -3.2 -3C-2.86 -3.93 -1.87 -4.33 -1.2 -5C-0.8 -4.53 -0.4 -4.07 0 -3.6C0.4 -4.07 0.8 -4.53 1.2 -5C1.87 -4.33 2.86 -3.93 3.2 -3C3.62 -1.86 4.16 0.1 3.6 1.5C3.04 2.9 1.2 3.83 0 5Z" fill="url(#ptffd3dc)"/>',
	},
	petal1: {
		box: [-5.2, -6.2, 10.4, 12.4],
		svg: '<defs><linearGradient id="ptffe9b0" gradientUnits="userSpaceOnUse" x1="0" y1="-5" x2="0" y2="5"><stop offset="0" stop-color="#ffe9b0"/><stop offset="1" stop-color="#f3b84c"/></linearGradient></defs><path d="M0 5C-1.2 3.83 -3.04 2.9 -3.6 1.5C-4.16 0.1 -3.62 -1.86 -3.2 -3C-2.86 -3.93 -1.87 -4.33 -1.2 -5C-0.8 -4.53 -0.4 -4.07 0 -3.6C0.4 -4.07 0.8 -4.53 1.2 -5C1.87 -4.33 2.86 -3.93 3.2 -3C3.62 -1.86 4.16 0.1 3.6 1.5C3.04 2.9 1.2 3.83 0 5Z" fill="url(#ptffe9b0)"/>',
	},
	petal2: {
		box: [-5.2, -6.2, 10.4, 12.4],
		svg: '<defs><linearGradient id="ptffb3a8" gradientUnits="userSpaceOnUse" x1="0" y1="-5" x2="0" y2="5"><stop offset="0" stop-color="#ffb3a8"/><stop offset="1" stop-color="#d9574b"/></linearGradient></defs><path d="M0 5C-1.2 3.83 -3.04 2.9 -3.6 1.5C-4.16 0.1 -3.62 -1.86 -3.2 -3C-2.86 -3.93 -1.87 -4.33 -1.2 -5C-0.8 -4.53 -0.4 -4.07 0 -3.6C0.4 -4.07 0.8 -4.53 1.2 -5C1.87 -4.33 2.86 -3.93 3.2 -3C3.62 -1.86 4.16 0.1 3.6 1.5C3.04 2.9 1.2 3.83 0 5Z" fill="url(#ptffb3a8)"/>',
	},
	"mouth:o": {
		box: [167.5, 112.5, 7.1, 8.1],
		svg: '<ellipse cx="171" cy="116.400" rx="2.100" ry="2.500" fill="#9a393c"/><ellipse cx="171" cy="117.600" rx="1.300" ry="1" fill="#ee8784"/><ellipse cx="171" cy="116.400" rx="2.100" ry="2.500" fill="none" stroke="#8d3432" stroke-width=".45"/>',
	},
	book: {
		box: [118, 150, 104, 58],
		svg: '<defs><linearGradient id="c" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#b9543f"/><stop offset=".42" stop-color="#a84433"/><stop offset=".5" stop-color="#7d2f26"/><stop offset=".58" stop-color="#b04a38"/><stop offset="1" stop-color="#c9634c"/></linearGradient><linearGradient id="p" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#fffaf0"/><stop offset="1" stop-color="#e6d8bf"/></linearGradient></defs><path d="M170 157C156 150 138 150 123 154V200H217V154C202 150 184 150 170 157Z" fill="url(#p)" stroke="#a98f6d" stroke-width=".7"/><path d="M127 153.400C141 150.800 157 152 170 159C183 152 199 150.800 213 153.400" fill="none" stroke="#c9b795" stroke-width=".7"/><path d="M170 162.500C157 156 139 155.500 121 159V206H219V159C201 155.500 183 156 170 162.500Z" fill="url(#c)" stroke="#6e2a22" stroke-width=".9" stroke-linejoin="round"/><path d="M126.500 164C140 161.500 153 162.200 163.500 166.500V203H126.500ZM213.500 164C200 161.500 187 162.200 176.500 166.500V203H213.500Z" fill="none" stroke="#e8b27a" stroke-opacity=".75" stroke-width=".9"/><path d="M195 174L198.200 180.800L205 184L198.200 187.200L195 194L191.800 187.200L185 184L191.800 180.800Z" fill="#f0c48c" fill-opacity=".9"/><path d="M170 162.500V206" stroke="#5c211b" stroke-opacity=".55" stroke-width="1.200"/>',
	},
	page: {
		box: [169, 144, 50, 34],
		svg: '<defs><linearGradient id="q" x1="0" y1="0" x2="1" y2="0"><stop offset="0" stop-color="#e4d6bb"/><stop offset=".3" stop-color="#fffaf0"/></linearGradient></defs><path d="M170 157C184 147 201 146 216 149.500V176H170Z" fill="url(#q)" stroke="#b39a76" stroke-width=".7"/>',
	},
	terminal: {
		box: [112, 144, 116, 64],
		svg: '<defs><linearGradient id="f" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#5a6675"/><stop offset=".06" stop-color="#3a4452"/><stop offset="1" stop-color="#2a323d"/></linearGradient><linearGradient id="s" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#16241f"/><stop offset="1" stop-color="#0d1517"/></linearGradient></defs><rect x="114" y="146" width="112" height="70" rx="7" fill="url(#f)" stroke="#1d242d" stroke-width=".9"/><rect x="118.500" y="150.500" width="103" height="60" rx="3.500" fill="url(#s)"/><path d="M118.500 158V154A3.500 3.500 0 0 1 122 150.500H218A3.500 3.500 0 0 1 221.500 154V158Z" fill="#24332f"/><circle cx="123.500" cy="154.300" r="1.300" fill="#e8776a"/><circle cx="128" cy="154.300" r="1.300" fill="#e9bd62"/><circle cx="132.500" cy="154.300" r="1.300" fill="#74c58a"/><path d="M120 211L146 150.500H158L132 211Z" fill="#fff" fill-opacity=".035"/>',
	},
	prompt: {
		box: [122, 160, 7, 8],
		svg: '<path d="M123.500 162L126.800 164.200L123.500 166.400" fill="none" stroke="#7fe3a0" stroke-width="1.500" stroke-linecap="round" stroke-linejoin="round"/>',
	},
	code: {
		box: [130, 162, 64, 5],
		svg: '<rect x="130.500" y="162.600" width="26" height="3.200" rx="1.600" fill="#7fe3a0"/><rect x="159.500" y="162.600" width="14" height="3.200" rx="1.600" fill="#5aa9c9"/><rect x="176.500" y="162.600" width="16" height="3.200" rx="1.600" fill="#7fe3a0" fill-opacity=".6"/>',
	},
	cursor: {
		box: [0, 0, 5, 6],
		svg: '<rect x=".5" y=".5" width="4" height="5" rx=".8" fill="#b8f5cb"/>',
	},
	globeStand: {
		box: [136, 144, 68, 64],
		svg: '<defs><linearGradient id="b" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#e2b870"/><stop offset="1" stop-color="#9a6a35"/></linearGradient></defs><path d="M152 206C152 201 160 200 165 199.500V196H175V199.500C180 200 188 201 188 206Z" fill="url(#b)" stroke="#6f4a24" stroke-width=".8" stroke-linejoin="round"/><path d="M153 150A28.500 28.500 0 1 0 193 156" fill="none" stroke="#6f4a24" stroke-width="4.600" stroke-linecap="round"/><path d="M153 150A28.500 28.500 0 1 0 193 156" fill="none" stroke="url(#b)" stroke-width="3" stroke-linecap="round"/>',
	},
	globe: {
		box: [146, 148, 48, 48],
		svg: '<defs><radialGradient id="o" cx=".36" cy=".3" r=".8"><stop offset="0" stop-color="#8fd3ea"/><stop offset=".55" stop-color="#4a9fc9"/><stop offset="1" stop-color="#276a9b"/></radialGradient></defs><circle cx="170" cy="172" r="23.200" fill="url(#o)"/>',
	},
	land: {
		box: [146, 150, 112, 44],
		svg: '<g fill="#8cc271" stroke="#5e9a55" stroke-width=".7"><path d="M152 158C158 153 166 156 166 161C166 166 160 166 160 171C160 177 155 178 152 172C150 167 147 163 152 158ZM163 181C168 178 173 182 171 187C169 191 163 190 162 186ZM180 156C187 153 196 156 197 163C198 169 192 169 190 174C188 180 182 179 182 173C182 168 176 166 176 161C176 158 178 157 180 156ZM190 184C194 182 198 184 197 188C195 191 189 189 190 184Z"/><path d="M152 158C158 153 166 156 166 161C166 166 160 166 160 171C160 177 155 178 152 172C150 167 147 163 152 158ZM163 181C168 178 173 182 171 187C169 191 163 190 162 186ZM180 156C187 153 196 156 197 163C198 169 192 169 190 174C188 180 182 179 182 173C182 168 176 166 176 161C176 158 178 157 180 156ZM190 184C194 182 198 184 197 188C195 191 189 189 190 184Z" transform="translate(56 0)"/></g>',
	},
	globeShine: {
		box: [146, 148, 48, 48],
		svg: '<defs><radialGradient id="h" cx=".34" cy=".28" r=".82"><stop offset="0" stop-color="#fff" stop-opacity=".5"/><stop offset=".3" stop-color="#fff" stop-opacity=".08"/><stop offset=".62" stop-color="#0d2c4a" stop-opacity="0"/><stop offset="1" stop-color="#0d2c4a" stop-opacity=".45"/></radialGradient></defs><circle cx="170" cy="172" r="23.200" fill="url(#h)" stroke="#1f5078" stroke-width=".9"/><path d="M155.500 163.500C157 159 160.500 156 164.500 155" fill="none" stroke="#fff" stroke-opacity=".75" stroke-width="1.800" stroke-linecap="round"/>',
	},
	plane: {
		box: [-15, -11, 31, 23],
		svg: '<path d="M-13.500 -1.500L14 -9.500L4 9.500L-1 2.500Z" fill="#fdfdfb" stroke="#8798a8" stroke-width=".8" stroke-linejoin="round"/><path d="M14 -9.500L-1 2.500L-3 9L4 9.500Z" fill="#dbe6ee" stroke="#8798a8" stroke-width=".8" stroke-linejoin="round"/><path d="M14 -9.500L-13.500 -1.500L-1 2.500Z" fill="#fff" stroke="#8798a8" stroke-width=".8" stroke-linejoin="round"/>',
	},
};
