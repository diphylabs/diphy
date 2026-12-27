// SPDX-License-Identifier: AGPL-3.0-or-later

package track

import "strings"

// ports names the ports ships most often give as a UN/LOCODE, the five letters
// (country and place) the AIS guidelines ask for. Others show as they were entered.
var ports = map[string]string{
	"AEDXB": "Dubai", "AEFJR": "Fujairah", "AEJEA": "Jebel Ali", "ARBUE": "Buenos Aires", "AUBNE": "Brisbane", "AUFRE": "Fremantle",
	"AUMEL": "Melbourne", "AUSYD": "Sydney", "BEANR": "Antwerp", "BEGNE": "Ghent", "BEOST": "Ostend", "BEZEE": "Zeebrugge",
	"BGVAR": "Varna", "BRPNG": "Paranaguá", "BRRIO": "Rio de Janeiro", "BRSSZ": "Santos", "CAHAL": "Halifax", "CAMTR": "Montreal",
	"CAVAN": "Vancouver", "CLVAP": "Valparaíso", "CNNGB": "Ningbo", "CNSHA": "Shanghai", "CNSHK": "Shekou", "CNTAO": "Qingdao",
	"CNTXG": "Tianjin", "CNXMN": "Xiamen", "CNYTN": "Yantian", "COCTG": "Cartagena", "DEBRE": "Bremen", "DEBRV": "Bremerhaven",
	"DEBRB": "Brunsbüttel", "DECUX": "Cuxhaven", "DEEME": "Emden", "DEHAM": "Hamburg", "DEKEL": "Kiel", "DELBC": "Lübeck",
	"DERSK": "Rostock", "DESAS": "Sassnitz", "DEWVN": "Wilhelmshaven", "DKAAR": "Aarhus", "DKCPH": "Copenhagen", "DKEBJ": "Esbjerg",
	"DKFRC": "Fredericia", "DKSKA": "Skagen", "EETLL": "Tallinn", "EGALY": "Alexandria", "EGPSD": "Port Said", "EGSUZ": "Suez",
	"ESALG": "Algeciras", "ESBCN": "Barcelona", "ESBIO": "Bilbao", "ESCAR": "Cartagena", "ESGIJ": "Gijón", "ESLPA": "Las Palmas",
	"ESVGO": "Vigo", "ESVLC": "Valencia", "FIHEL": "Helsinki", "FIKTK": "Kotka", "FITKU": "Turku", "FOTHO": "Tórshavn",
	"FRBES": "Brest", "FRBOD": "Bordeaux", "FRCQF": "Calais", "FRDKK": "Dunkirk", "FRFOS": "Fos-sur-Mer", "FRLEH": "Le Havre",
	"FRMRS": "Marseille", "FRNTE": "Nantes", "FRURO": "Rouen", "GBABD": "Aberdeen", "GBBEL": "Belfast", "GBBRS": "Bristol",
	"GBDVR": "Dover", "GBFXT": "Felixstowe", "GBGRG": "Grangemouth", "GBHUL": "Hull", "GBHRW": "Harwich", "GBIMM": "Immingham",
	"GBLGP": "London Gateway", "GBLIV": "Liverpool", "GBLON": "London", "GBMME": "Teesport", "GBNCL": "Newcastle", "GBSOU": "Southampton",
	"GBTIL": "Tilbury", "GEPTI": "Poti", "GIGIB": "Gibraltar", "GRPIR": "Piraeus", "GRSKG": "Thessaloniki", "HKHKG": "Hong Kong",
	"HRRJK": "Rijeka", "IDJKT": "Jakarta", "IEDUB": "Dublin", "IEORK": "Cork", "ILASH": "Ashdod", "ILHFA": "Haifa",
	"INMUN": "Mundra", "INNSA": "Nhava Sheva", "ISREY": "Reykjavík", "ITAUG": "Augusta", "ITGIT": "Gioia Tauro", "ITGOA": "Genoa",
	"ITLIV": "Livorno", "ITNAP": "Naples", "ITRAN": "Ravenna", "ITSPE": "La Spezia", "ITTRS": "Trieste", "ITVCE": "Venice",
	"JPNGO": "Nagoya", "JPTYO": "Tokyo", "JPUKB": "Kobe", "JPYOK": "Yokohama", "KRINC": "Incheon", "KRPUS": "Busan",
	"LBBEY": "Beirut", "LKCMB": "Colombo", "LTKLJ": "Klaipėda", "LVRIX": "Riga", "LVVNT": "Ventspils", "MAAGA": "Agadir",
	"MACAS": "Casablanca", "MAPTM": "Tanger Med", "MTMLA": "Valletta", "MTMAR": "Marsaxlokk", "MXVER": "Veracruz", "MYPKG": "Port Klang",
	"NGAPP": "Apapa", "NGLOS": "Lagos", "NLAMS": "Amsterdam", "NLDHR": "Den Helder", "NLDOR": "Dordrecht", "NLDZL": "Delfzijl",
	"NLEEM": "Eemshaven", "NLHAR": "Harlingen", "NLIJM": "IJmuiden", "NLMOE": "Moerdijk", "NLRTM": "Rotterdam", "NLSCE": "Scheveningen",
	"NLTNZ": "Terneuzen", "NLVLI": "Vlissingen", "NLVLA": "Vlaardingen", "NOBGO": "Bergen", "NOKRS": "Kristiansand", "NOMON": "Mongstad",
	"NOOSL": "Oslo", "NOSVG": "Stavanger", "NOTRD": "Trondheim", "NZAKL": "Auckland", "OMSLL": "Salalah", "PABLB": "Balboa",
	"PACTB": "Cristóbal", "PECLL": "Callao", "PHMNL": "Manila", "PKKHI": "Karachi", "PLGDN": "Gdańsk", "PLGDY": "Gdynia",
	"PLSZZ": "Szczecin", "PLSWI": "Świnoujście", "PTLEI": "Leixões", "PTLIS": "Lisbon", "PTSET": "Setúbal", "PTSIE": "Sines",
	"ROCND": "Constanța", "RULED": "Saint Petersburg", "RUNVS": "Novorossiysk", "RUULU": "Ust-Luga", "SAJED": "Jeddah", "SEGOT": "Gothenburg",
	"SEHEL": "Helsingborg", "SELUL": "Luleå", "SEMMA": "Malmö", "SESTO": "Stockholm", "SETRG": "Trelleborg", "SGSIN": "Singapore",
	"SIKOP": "Koper", "SNDKR": "Dakar", "THLCH": "Laem Chabang", "TRALI": "Aliağa", "TRIST": "Istanbul", "TRIZM": "Izmir",
	"TRMER": "Mersin", "TWKHH": "Kaohsiung", "UAODS": "Odesa", "USBAL": "Baltimore", "USBOS": "Boston", "USCHS": "Charleston",
	"USHOU": "Houston", "USLAX": "Los Angeles", "USLGB": "Long Beach", "USMIA": "Miami", "USMSY": "New Orleans", "USNYC": "New York",
	"USOAK": "Oakland", "USORF": "Norfolk", "USPHL": "Philadelphia", "USSAV": "Savannah", "USSEA": "Seattle", "UYMVD": "Montevideo",
	"VNSGN": "Ho Chi Minh City", "ZACPT": "Cape Town", "ZADUR": "Durban",
}

// Port names the port in an AIS destination that gives it as a UN/LOCODE ("NLRTM",
// "NL RTM", "GBHUL>NLAMS": the last one is where the ship goes), or is empty.
func Port(destination string) string {
	d := strings.ToUpper(destination)
	if i := strings.LastIndex(d, ">"); i >= 0 {
		d = d[i+1:]
	}
	words := strings.FieldsFunc(d, func(r rune) bool { return (r < 'A' || r > 'Z') && (r < '0' || r > '9') })
	if len(words) == 0 {
		return ""
	}
	if name := ports[words[0]]; name != "" {
		return name
	}
	if len(words) > 1 && len(words[0]) == 2 { // NL RTM
		return ports[words[0]+words[1]]
	}
	return ""
}
