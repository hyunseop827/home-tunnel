// 두 프로그램이 띄우는 글자를 모아 둔 파일. 따옴표 안의 글자만 고치고 다시 빌드하면 바뀜.
//
// 적는 모양 (C의 #define, 자바의 static final String과 같은 일을 함):
//
//	// 출력 위치 | 출력 조건
//	const 이름 = "글자"
//
// 출력 위치:
//
//	클라이언트 터미널   bin/tunnel-client를 친 창
//	서버 터미널         홈서버에서 bin/tunnel-server를 친 창
//	서버 로그           저절로 켜진 tunnel-server가 적는 곳. sudo journalctl -u tunnel-server 로 봄
//
// %s나 %d 자리에는 프로그램이 값을 넣음. C의 printf와 같아서 개수와 순서는 그대로 두어야 함.
// 여러 줄인 글자는 따옴표 대신 ` 로 감쌈.
//
// 고친 다음: go build -o bin/tunnel-client ./cmd/tunnel-client
package text

// ==================== 켤 때 ====================

// 클라이언트 터미널 | 키 A가 없음 (앞에 파일 위치가 붙음)
const NoKey = "this computer has no key yet. Run this first: tunnel-client -k"

// 클라이언트 터미널 | 저장된 workers 주소가 없음
const ClientNoWorker = "the address of the Worker is not saved yet. Run this first: tunnel-client -w ADDRESS"

// 클라이언트 터미널, 서버 로그 | 다른 계정도 키 파일을 볼 수 있음 (%o: 바꿀 권한, %s: 파일)
const KeyRights = "other accounts have too many rights on a key. Run this first: chmod %o %s"

// 클라이언트 터미널, 서버 로그 | 키 파일의 내용이 키가 아님 (앞에 파일 위치가 붙음)
// 서버 터미널 | -r 뒤에 적은 것이 키가 아님
const NotAKey = "this is not a key. A key has 44 characters"

// ==================== 연결할 때 ====================

// 클라이언트 터미널, 서버 로그 | workers에 붙음
const WorkerConnected = "connected to the Worker"

// 클라이언트 터미널, 서버 로그 | workers에 못 붙음 (%s: 이유)
const WorkerFailed = "not connected to the Worker: %s"

// 바로 위의 %s 자리 | workers까지는 갔는데 거기에 홈서버가 없음
const ServerNotThere = "the home server is not there. Is it on, is tunnel-server running, and does it have the key of this computer and the address of the Worker?"

// 클라이언트 터미널 | 홈서버가 5초 동안 답하지 않음
const NoAnswer = "no answer from the home server"

// 클라이언트 터미널 | 홈서버와 연결됨 (%s: 아래의 Direct나 ThroughWorker)
const Connected = "connected to the home server (%s)"

// 위의 %s 자리 | 뚫려서 직통으로 감 (%s: 주소)
const Direct = "directly, %s"

// 위의 %s 자리 | 안 뚫려서 workers를 거쳐 감
const ThroughWorker = "through the Worker"

// 클라이언트 터미널, 서버 로그 | 두 프로그램의 버전이 다름 (%s: Direct나 ThroughWorker, %d: 상대의 버전, %d: 내 버전)
const OtherVersion = "the other side (%s) uses packet version %d, but this is version %d. Update both programs"

// 클라이언트 터미널, 서버 로그 | 운영체제가 준 수신 버퍼가 4MB보다 작음 (%d: 받은 크기)
const SmallBuffer = "the system only gives a receive buffer of %d KB, so large files are slow. See README.md"

// ==================== 파일을 옮길 때 (-u, -d) ====================

// 클라이언트 터미널 | -u로 올리는데 홈서버에 그 폴더가 없음 (%s: 폴더)
const NoFolderThere = "there is no folder %s on the home server"

// 클라이언트 터미널 | -d로 받는데 클라이언트에 그 폴더가 없음 (%s: 폴더)
const NoFolderHere = "there is no folder %s on this computer"

// 클라이언트 터미널 | 같은 이름이 이미 있음. 답이 y면 바꾸고, 아니면 그것만 빼고 옮김 (%s: 폴더, %s: 이름들)
const Replace = "Already in %s: %s\nReplace? (y/n)"

// 클라이언트 터미널 | 파일 이름 자리에 . 이나 .. 이나 / 를 적음 (%s: 적은 것)
const NotAName = "%s is not the name of a file or a folder"

// 클라이언트 터미널 | 이름이 같은 것을 두 개 적음. 예: a/x.txt b/x.txt (%s: 이름)
const SameName = "more than one of them has the name %s"

// 클라이언트 터미널 | 폴더 안에 다른 폴더를 가리키는 링크가 있음 (앞에 이름이 붙음)
const FolderLink = "left out, because it is a link to a folder"

// 클라이언트 터미널 | 파일도 폴더도 아닌 것을 옮기려고 함 (앞에 이름이 붙음)
const NotAFile = "left out, because it is not a file"

// 클라이언트 터미널 | 다 옮겼는데 못 옮긴 것이 있음 (%d: 개수)
const SomeFailed = "%d could not be copied"

// 클라이언트 터미널 | 옮기는 중에 Ctrl-C를 누름
const Stopped = "stopped. Only the files above are complete"

// 클라이언트 터미널 | 옮기는 중에 연결이 끊김
const Broken = "the connection broke. Only the files above are complete"

// ==================== 옵션을 잘못 쳤을 때 ====================

// 클라이언트 터미널 | -u와 -d를 같이 침
const BothWays = "only one of -u and -d at a time"

// 클라이언트 터미널 | -u나 -d 뒤에 파일 이름이 없음
const NoNames = "which file? For example: tunnel-client -u a.txt"

// 클라이언트 터미널 | -u도 -d도 없이 -o만 침
const OnlyOutput = "-o only goes with -u or -d"

// 클라이언트 터미널 | 옵션이 아닌 말을 침. 예: bin/tunnel-client a.txt (%s: 친 말)
const ClientUnknown = "unknown option: %s (see tunnel-client -l)"

// 서버 터미널 | 옵션이 아닌 말을 침 (%s: 친 말)
const ServerUnknown = "unknown option: %s (see tunnel-server -l)"

// ==================== 처음 한 번만 하는 설정 (-k, -w, -r) ====================

// 클라이언트 터미널 | -k로 키 A를 새로 만듦 (%s: 폴더)
const KeysMade = "Made new keys in %s"

// 클라이언트 터미널 | -k를 쳤는데 키 A가 이미 있음 (%s: 폴더)
const KeysThere = "There already are keys in %s"

// 클라이언트 터미널 | 위의 둘 중 하나가 나온 바로 다음 (%s: 공개키 A)
const RegisterKey = `Now register the public key. Run this on the home server:

  bin/tunnel-server -r %s
`

// 클라이언트 터미널 | -w로 workers 주소를 저장함 (%s: 주소)
const ClientSaved = `Saved. The home server needs it too. Run this there:

  bin/tunnel-server -w %s
`

// 서버 터미널 | -r이나 -w로 저장함
const ServerSaved = `Saved. tunnel-server uses it from the next start on:

  sudo systemctl restart tunnel-server
`

// ==================== 서버 로그 ====================

// 서버 로그 | 등록된 공개키 A가 없음 (앞에 파일 위치가 붙음)
const NotRegistered = "no client is registered yet. Run this first: tunnel-server -r PUBLIC_KEY"

// 서버 로그 | 저장된 workers 주소가 없음
const ServerNoWorker = "the address of the Worker is not saved yet, so the client cannot find this computer. Run this first: tunnel-server -w ADDRESS"

// 서버 로그 | 켜져서 클라이언트를 기다림 (%s: UDP를 받는 주소, %s: sshd의 주소)
const Waiting = "waiting for UDP on %s, passing connections to %s"

// 서버 로그 | 등록된 키 A가 아닌 클라이언트가 옴 (%s: Direct나 ThroughWorker)
const Refused = "refused a client (%s), its key is not registered"

// 서버 로그 | 클라이언트와 연결됨 (%s: Direct나 ThroughWorker)
const NewSession = "new session (%s)"

// 서버 로그 | 뚫렸거나 와이파이가 바뀌어서 다른 길로 감 (%s: Direct나 ThroughWorker)
const OtherWay = "the client now takes another way (%s)"

// 서버 로그 | tunnel-client가 꺼짐
const SessionStopped = "session ended: tunnel-client was stopped"

// 서버 로그 | 클라이언트가 24시간 동안 조용함
const SessionQuiet = "session ended: the client was quiet for too long"

// 서버 로그 | ssh가 sshd에 붙음 (%d: 번호, %s: sshd의 주소)
const StreamOpen = "stream %d: connected to %s"

// 서버 로그 | ssh가 sshd에 못 붙음 (%d: 번호, %s: sshd의 주소, %s: 이유)
const StreamFailed = "stream %d: cannot connect to %s: %s"

// 서버 로그 | 클라이언트 쪽이 ssh를 갑자기 닫음 (%d: 번호, %d: 이유의 번호)
const StreamClosed = "stream %d: the other side closed it (reason %d)"

// 서버 로그 | ssh가 끝남 (%d: 번호, 보낸 조각, 다시 보낸 횟수, 한꺼번에 보내는 조각, %s: 왕복 시간, 제일 짧은 왕복 시간)
const StreamEnd = "stream %d: end (%d pieces sent, %d times sent again, up to %d at once, round trip %s, lowest %s)"

// ==================== 옵션 목록 ====================

// 클라이언트 터미널 | -l이나 -h를 침. 없는 옵션을 쳐도 나옴
const ClientHelp = `Usage: tunnel-client [OPTION]

Without an option it logs in to the home server. "exit" ends it.

  -u, --upload FILE...      send files or folders to the home server
  -d, --download FILE...    get files or folders from the home server
  -o, --output FOLDER       where -u or -d puts them
  -l, --list, -h, --help    show this list

Only once, to set it up:

  -k, --keygen              make the keys of this computer
  -w, --worker ADDRESS      save the address of the Worker

To find a problem:

  --server ADDRESS:PORT     connect to this address, without the Worker

Examples:

  tunnel-client -u a.txt b.txt         both go to the home folder of the home server
  tunnel-client -u a.txt -o developer  a.txt goes to the folder developer there
  tunnel-client -d a.txt               a.txt comes from the home folder there to ~/Downloads
  tunnel-client -d a.txt -o .          a.txt comes from there to this folder
  tunnel-client -d 'photos/*.jpg'      all the .jpg files of the folder photos there
`

// 서버 터미널 | -l이나 -h를 침. 없는 옵션을 쳐도 나옴
const ServerHelp = `Usage: tunnel-server [OPTION]

Without an option it waits for the client. systemd starts it at boot.

  -l, --list, -h, --help      show this list

Only once, to set it up:

  -r, --register PUBLIC_KEY   only let the client with this key connect
  -w, --worker ADDRESS        save the address of the Worker

To change where it listens and connects to:

  --listen ADDRESS:PORT       address to wait for UDP (127.0.0.1:9000)
  --target ADDRESS:PORT       address of sshd (127.0.0.1:22)
`
